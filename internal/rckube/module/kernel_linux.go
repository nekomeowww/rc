/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package module

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

// Source: https://github.com/torvalds/linux/blob/v6.12/include/uapi/linux/kvm.h#L634-L662
// Reference: KVM API documentation, "4.1 KVM_GET_API_VERSION"
// (https://github.com/torvalds/linux/blob/v6.12/Documentation/virt/kvm/api.rst)
// NOTICE: KVM_GET_API_VERSION is _IO(KVMIO, 0x00) with KVMIO 0xAE. _IO
// encodes no direction and no size, so the request number is KVMIO<<8 | 0x00
// (include/uapi/asm-generic/ioctl.h). golang.org/x/sys/unix does not define
// it, so it is hand-coded here.
const kvmGetAPIVersion = 0xAE << 8

type systemKernel struct{}

func newSystemKernel() Kernel { return systemKernel{} }

func (systemKernel) Stat(path string) (Node, error) {
	var stat unix.Stat_t

	err := unix.Stat(path, &stat)
	if err != nil {
		return Node{}, &os.PathError{Op: "stat", Path: path, Err: err}
	}

	node := Node{Type: NodeTypeOther}

	switch stat.Mode & unix.S_IFMT {
	case unix.S_IFCHR:
		node.Type = NodeTypeCharDevice
	case unix.S_IFBLK:
		node.Type = NodeTypeBlockDevice
	case unix.S_IFSOCK:
		node.Type = NodeTypeSocket
	case unix.S_IFDIR:
		node.Type = NodeTypeDirectory
	case unix.S_IFREG:
		node.Type = NodeTypeRegular
		node.Size = stat.Size
	}

	if node.Type == NodeTypeCharDevice || node.Type == NodeTypeBlockDevice {
		node.Major = unix.Major(uint64(stat.Rdev)) //nolint:unconvert // Rdev is uint32 on some architectures
		node.Minor = unix.Minor(uint64(stat.Rdev)) //nolint:unconvert // Rdev is uint32 on some architectures
	}

	return node, nil
}

func (systemKernel) FilesystemMagic(path string) (int64, error) {
	var st unix.Statfs_t

	err := unix.Statfs(path, &st)
	if err != nil {
		return 0, &os.PathError{Op: "statfs", Path: path, Err: err}
	}

	return int64(st.Type), nil //nolint:unconvert // f_type is int32 on some architectures
}

func (systemKernel) OpenReadWrite(path string) error {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return denied(&os.PathError{Op: "open", Path: path, Err: err})
	}

	err = unix.Close(fd)
	if err != nil {
		return fmt.Errorf("close %s: %w", path, err)
	}

	return nil
}

func (systemKernel) KVMAPIVersion(path string) (int, error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return 0, denied(&os.PathError{Op: "open", Path: path, Err: err})
	}

	defer func() { _ = unix.Close(fd) }()

	version, err := unix.IoctlRetInt(fd, kvmGetAPIVersion)
	if err != nil {
		return 0, fmt.Errorf("ioctl KVM_GET_API_VERSION on %s: %w", path, err)
	}

	return version, nil
}

// CreateUserNamespace starts this executable in a new user namespace that
// maps the caller's uid and gid to root, and kills it right away. Only
// starting the child decides: once exec succeeds, clone(CLONE_NEWUSER) and
// the ID maps succeeded. The child is killed instead of left to run, because
// whatever this executable is (a test binary runs its whole suite whatever
// its arguments) it must not run its own probes again. Reading
// /proc/sys/user/max_user_namespaces is not enough: seccomp, AppArmor, and
// SELinux policies can refuse clone(CLONE_NEWUSER) even when the sysctl
// allows it (user_namespaces(7)).
func (systemKernel) CreateUserNamespace(ctx context.Context) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve rc-kube executable: %w", err)
	}

	cmd := exec.CommandContext(ctx, executable, "help")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags: syscall.CLONE_NEWUSER,
		UidMappings: []syscall.SysProcIDMap{
			{
				ContainerID: 0,
				HostID:      os.Getuid(),
				Size:        1,
			},
		},
		GidMappings: []syscall.SysProcIDMap{
			{
				ContainerID: 0,
				HostID:      os.Getgid(),
				Size:        1,
			},
		},
		GidMappingsEnableSetgroups: false,
	}

	err = cmd.Start()
	if err != nil {
		return denied(fmt.Errorf("start a process in a new user namespace: %w", err))
	}

	// NOTICE: the exit status is the SIGKILL sent here, so it carries no
	// answer; only the error from Start above does.
	_ = cmd.Process.Kill()
	_ = cmd.Wait()

	return nil
}

// denied wraps err with ErrDenied when the kernel refused the operation.
func denied(err error) error {
	for _, errno := range []unix.Errno{unix.EPERM, unix.EACCES, unix.ENOSPC, unix.EINVAL, unix.ENOSYS, unix.EROFS} {
		if errors.Is(err, errno) {
			return fmt.Errorf("%w: %w", ErrDenied, err)
		}
	}

	return err
}
