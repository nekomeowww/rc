//go:build linux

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

package dockerd

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"

	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	kmsgPath = "/dev/kmsg"

	// Linux character device 1:11 is the kernel log buffer (/dev/kmsg),
	// created with 0644 by devtmpfs.
	//
	// Source: https://github.com/torvalds/linux/blob/v6.12/Documentation/admin-guide/devices.txt
	// Source: https://github.com/torvalds/linux/blob/v6.12/drivers/char/mem.c
	kmsgMajor             = 1
	kmsgMinor             = 11
	kmsgMode  os.FileMode = 0o644
)

// kmsgFS checks and creates /dev/kmsg under the Pod root. Paths are absolute
// in-Pod paths ("/dev/kmsg").
//
// NOTICE: an interface because mknod(2) needs CAP_MKNOD and only runs on
// Linux, so tests replace it with a fake.
type kmsgFS interface {
	Stat(name string) error
	Mknod(name string, mode uint32, dev int) error
	Chmod(name string, mode os.FileMode) error
}

func newKmsgFS(root string) kmsgFS { return newRootFS(root) }

// prepareKmsg creates /dev/kmsg (char 1:11, 0644) before the first dockerd
// start in VM-isolated privileged mode. Kata Containers microVMs omit
// /dev/kmsg from the privileged sidecar container's /dev even though the
// guest kernel supports it, causing nested Kubernetes workloads such as kind
// (kubelet) to fail on startup.
//
// Non-privileged modes and unsafe privileged mode are skipped: unprivileged
// mode lacks CAP_MKNOD, and unsafe privileged mode shares the host kernel,
// whose ring buffer should not be exposed by creating /dev/kmsg.
//
// A failure is only logged and dockerd starts anyway, matching prepareCgroup:
// dockerd still runs ordinary containers even when /dev/kmsg cannot be
// prepared.
func (m *Module) prepareKmsg() {
	if m.config.Mode != runtimedef.DockerModePrivileged || m.kmsg == nil {
		return
	}

	created, err := ensureKmsg(m.kmsg)
	if err != nil {
		m.logger.Warn("Could not prepare /dev/kmsg for dockerd, so nested Kubernetes workloads may fail to start",
			"path", kmsgPath, "error", err)

		return
	}

	if created {
		m.logger.Info("Prepared /dev/kmsg for dockerd", "path", kmsgPath)
	}
}

// ensureKmsg creates /dev/kmsg as character device 1:11 with mode 0644 when
// it does not exist yet. It reports whether it created the node.
func ensureKmsg(fs kmsgFS) (bool, error) {
	err := fs.Stat(kmsgPath)
	if err == nil {
		return false, nil
	}

	if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("stat %s: %w", kmsgPath, err)
	}

	dev := int(unix.Mkdev(kmsgMajor, kmsgMinor))

	err = fs.Mknod(kmsgPath, unix.S_IFCHR|uint32(kmsgMode), dev)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("create %s: %w", kmsgPath, err)
	}

	// mknod(2) masks mode with the process umask; chmod restores 0644.
	err = fs.Chmod(kmsgPath, kmsgMode)
	if err != nil {
		return false, fmt.Errorf("chmod %s: %w", kmsgPath, err)
	}

	return true, nil
}

func (fs rootFS) Stat(name string) error {
	_, err := os.Stat(fs.path(name))
	if err != nil {
		return fmt.Errorf("stat device node: %w", err)
	}

	return nil
}

func (fs rootFS) Mknod(name string, mode uint32, dev int) error {
	err := unix.Mknod(fs.path(name), mode, dev)
	if err != nil {
		return &os.PathError{Op: "mknod", Path: fs.path(name), Err: err}
	}

	return nil
}

func (fs rootFS) Chmod(name string, mode os.FileMode) error {
	err := os.Chmod(fs.path(name), mode)
	if err != nil {
		return fmt.Errorf("chmod device node: %w", err)
	}

	return nil
}
