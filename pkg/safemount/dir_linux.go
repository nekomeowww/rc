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

package safemount

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// Source: https://github.com/torvalds/linux/blob/v6.12/include/uapi/linux/openat2.h#L26-L33
// Reference: https://man7.org/linux/man-pages/man2/openat2.2.html
// NOTICE: RESOLVE_NO_XDEV also stops at bind mounts of the same file system,
// which a comparison of st_dev values would miss.
const beneathResolve = unix.RESOLVE_BENEATH |
	unix.RESOLVE_NO_SYMLINKS |
	unix.RESOLVE_NO_MAGICLINKS |
	unix.RESOLVE_NO_XDEV

// Operation names in the *fs.PathError values that the *Beneath methods return.
const (
	opOpenBeneath   = "open beneath"
	opMkdirBeneath  = "mkdir beneath"
	opWriteBeneath  = "write beneath"
	opDetachBeneath = "detach beneath"
	opRemoveBeneath = "remove beneath"
)

const dirOpenFlags = unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC

// NOTICE: openat2 returns EAGAIN when a concurrent rename or mount races
// with a RESOLVE_BENEATH lookup, and the man page asks callers to retry.
// The bound keeps a tenant that renames in a loop from stalling the caller.
const openat2Attempts = 8

// NOTICE: a tenant that keeps creating files in a directory that
// RemoveAllBeneath empties can make rmdir fail with ENOTEMPTY forever. The
// bound turns that into an error instead of a loop.
const removeAttempts = 8

// Dir is an O_PATH handle on a directory. It pins the directory it was
// opened on: renaming or replacing a path after the Dir was opened does not
// change what the Dir refers to.
type Dir struct {
	fd int
}

// OpenRoot opens the trusted absolute directory root, following symlinks and
// mounts in it. Use it only for a path that the caller owns, and the
// *Beneath methods of the returned Dir for every path below it.
func OpenRoot(root string) (*Dir, error) {
	if !path.IsAbs(root) {
		return nil, &fs.PathError{Op: "open root", Path: root, Err: fs.ErrInvalid}
	}

	fd, err := unix.Open(root, dirOpenFlags, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open root", Path: root, Err: err}
	}

	return &Dir{fd: fd}, nil
}

// Close releases the directory handle. Closing a Dir twice is a no-op.
func (d *Dir) Close() error {
	if d.fd < 0 {
		return nil
	}

	err := unix.Close(d.fd)
	d.fd = -1
	if err != nil {
		return fmt.Errorf("close directory handle: %w", err)
	}

	return nil
}

// OpenBeneath opens the directory rel below d. rel must be relative and must
// not contain "..". It fails with ErrSymlink when a component of rel is a
// symlink, and with ErrMountPoint when a component, including the last one,
// is a mount point.
func (d *Dir) OpenBeneath(rel string) (*Dir, error) {
	clean, err := cleanRel(rel)
	if err != nil {
		return nil, &fs.PathError{Op: opOpenBeneath, Path: rel, Err: err}
	}

	fd, err := openat2(d.fd, clean, dirOpenFlags, 0, beneathResolve)
	if err != nil {
		return nil, resolveError(opOpenBeneath, rel, err)
	}

	return &Dir{fd: fd}, nil
}

// MkdirAllBeneath creates the directory rel below d with every missing
// parent and returns a handle on it. Each directory it creates gets the
// permission bits of mode (minus the umask) and the owner uid and gid; pass
// -1 for both to keep the caller's IDs. Existing directories keep their
// owner and mode.
//
// It creates and opens one component at a time relative to the handle of
// its parent, so a tenant that swaps a component for a symlink makes it fail
// with ErrSymlink instead of creating a directory elsewhere.
func (d *Dir) MkdirAllBeneath(rel string, mode os.FileMode, uid, gid int) (*Dir, error) {
	clean, err := cleanRel(rel)
	if err != nil {
		return nil, &fs.PathError{Op: opMkdirBeneath, Path: rel, Err: err}
	}

	fd, err := openat2(d.fd, ".", dirOpenFlags, 0, beneathResolve)
	if err != nil {
		return nil, resolveError(opMkdirBeneath, ".", err)
	}

	current := &Dir{fd: fd}
	if clean == "." {
		return current, nil
	}

	done := ""
	for name := range strings.SplitSeq(clean, "/") {
		done = path.Join(done, name)

		next, err := current.mkdirChild(name, mode, uid, gid)
		_ = current.Close()
		if err != nil {
			return nil, resolveError(opMkdirBeneath, done, err)
		}

		current = next
	}

	return current, nil
}

// WriteFileBeneath writes data to the file rel below d, creating it with the
// permission bits of mode (minus the umask) or truncating it. It fails with
// ErrSymlink when any component of rel, including the file, is a symlink,
// and refuses to write to anything but a regular file.
func (d *Dir) WriteFileBeneath(rel string, data []byte, mode os.FileMode) error {
	clean, err := cleanRel(rel)
	if err != nil {
		return &fs.PathError{Op: opWriteBeneath, Path: rel, Err: err}
	}

	// NOTICE: O_NONBLOCK keeps the open from waiting for a reader when the
	// tenant planted a FIFO at rel; the file type check below rejects it.
	fd, err := openat2(
		d.fd,
		clean,
		unix.O_WRONLY|unix.O_CREAT|unix.O_TRUNC|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC,
		uint32(mode.Perm()),
		beneathResolve,
	)
	if err != nil {
		return resolveError(opWriteBeneath, rel, err)
	}

	file := os.NewFile(uintptr(fd), clean)
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("not a regular file")
	}
	if err == nil {
		_, err = file.Write(data)
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return &fs.PathError{Op: opWriteBeneath, Path: rel, Err: err}
	}

	return nil
}

// IsMountPoint reports whether d is the root of a mount. A Dir from
// OpenBeneath never is, because OpenBeneath does not cross mount points; a
// Dir from OpenRoot can be.
func (d *Dir) IsMountPoint() (bool, error) {
	mounted, err := isMountRoot(d.fd)
	if err != nil {
		return false, fmt.Errorf("check mount point: %w", err)
	}

	return mounted, nil
}

// Device returns the st_dev of the file system that holds d.
func (d *Dir) Device() (uint64, error) {
	var st unix.Stat_t

	err := unix.Fstat(d.fd, &st)
	if err != nil {
		return 0, fmt.Errorf("stat directory handle: %w", err)
	}

	return uint64(st.Dev), nil //nolint:unconvert // st.Dev is uint32 on some GOARCH values.
}

// PathInFilesystem returns the path of the directory inside its file
// system: the root of the mount that d was opened through, joined with the
// path of d below that mount. Pass it to WithinTree.
func (d *Dir) PathInFilesystem() (string, error) {
	link := "/proc/self/fd/" + strconv.Itoa(d.fd)

	mounts, err := readMountInfo("/proc/self/mountinfo")
	if err != nil {
		return "", err
	}

	fsPath, ok, err := pathInFilesystem(link, mounts)
	if err != nil {
		return "", err
	}

	if !ok {
		return "", errors.New("directory handle is not reachable from the root of this process")
	}

	return fsPath, nil
}

// DetachBeneath lazily unmounts (MNT_DETACH) the mount on the directory rel
// below d. Processes that still use the mount keep using it until they let
// go; new lookups of rel see the directory below. It fails with
// ErrNotMountPoint when nothing is mounted on rel and with ErrSymlink when a
// component of rel is a symlink. When several mounts are stacked on rel, it
// detaches the top one.
func (d *Dir) DetachBeneath(rel string) error {
	clean, err := cleanRel(rel)
	if err == nil && clean == "." {
		err = fs.ErrInvalid
	}
	if err != nil {
		return &fs.PathError{Op: opDetachBeneath, Path: rel, Err: err}
	}

	parent, err := d.OpenBeneath(path.Dir(clean))
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()

	// NOTICE: only the parent is resolved with RESOLVE_NO_XDEV. The last
	// component is opened without it so that the lookup steps onto the root of
	// the mount stacked on rel; symlinks stay forbidden.
	fd, err := openat2(parent.fd, path.Base(clean), dirOpenFlags, 0, beneathResolve&^unix.RESOLVE_NO_XDEV)
	if err != nil {
		return resolveError(opDetachBeneath, rel, err)
	}
	defer func() { _ = unix.Close(fd) }()

	mounted, err := isMountRoot(fd)
	if err != nil {
		return &fs.PathError{Op: opDetachBeneath, Path: rel, Err: err}
	}
	if !mounted {
		return &fs.PathError{Op: opDetachBeneath, Path: rel, Err: ErrNotMountPoint}
	}

	// NOTICE: umount2 takes only a path. /proc/self/fd/<fd> is a magic link
	// that the kernel resolves to the mount and dentry the handle pins, not by
	// name, so a rename or a planted symlink after the open cannot change the
	// target. UMOUNT_NOFOLLOW cannot be used: ksys_umount then drops
	// LOOKUP_FOLLOW and resolves the procfs link itself, which fails with
	// EINVAL.
	// Source: https://github.com/torvalds/linux/blob/v6.12/fs/namespace.c#L2028-L2032
	// Reference: https://github.com/kubevirt/kubevirt/blob/8b7cfeb4bc1634d428411b9d2f43b67f37c7d246/cmd/virt-chroot/main.go#L89-L130
	err = unix.Unmount(procSelfFD(fd), unix.MNT_DETACH)
	if err != nil {
		return &fs.PathError{Op: opDetachBeneath, Path: rel, Err: err}
	}

	return nil
}

// RemoveAllBeneath removes rel below d and everything it contains, like
// os.RemoveAll. A missing rel is not an error. It never deletes through a
// mount point: when rel or a directory below it is a mount point it stops
// and returns an error that wraps ErrMountPoint. A symlink is removed, never
// followed.
func (d *Dir) RemoveAllBeneath(rel string) error {
	clean, err := cleanRel(rel)
	if err == nil && clean == "." {
		err = fs.ErrInvalid
	}
	if err != nil {
		return &fs.PathError{Op: opRemoveBeneath, Path: rel, Err: err}
	}

	parent, err := d.OpenBeneath(path.Dir(clean))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()

	return removeEntry(parent.fd, path.Base(clean), clean)
}

// mkdirChild opens the directory name in d, creating it when it is missing.
func (d *Dir) mkdirChild(name string, mode os.FileMode, uid, gid int) (*Dir, error) {
	fd, err := openat2(d.fd, name, dirOpenFlags, 0, beneathResolve)
	if err == nil {
		return &Dir{fd: fd}, nil
	}
	if !errors.Is(err, unix.ENOENT) {
		return nil, err
	}

	created := true

	err = unix.Mkdirat(d.fd, name, uint32(mode.Perm()))
	if err != nil {
		if !errors.Is(err, unix.EEXIST) {
			return nil, fmt.Errorf("mkdirat: %w", err)
		}

		// Another writer created it between the open and the mkdir; it is
		// not ours to chown.
		created = false
	}

	// NOTICE: reopen through the parent handle instead of using a path: the
	// tenant may have replaced the new directory with a symlink already.
	fd, err = openat2(d.fd, name, dirOpenFlags, 0, beneathResolve)
	if err != nil {
		return nil, err
	}

	if created && (uid != -1 || gid != -1) {
		err := unix.Fchownat(fd, "", uid, gid, unix.AT_EMPTY_PATH)
		if err != nil {
			_ = unix.Close(fd)

			return nil, fmt.Errorf("fchownat: %w", err)
		}
	}

	return &Dir{fd: fd}, nil
}

// removeEntry removes name in the directory dirfd and, for a directory,
// everything below it. display names the entry in errors.
func removeEntry(dirfd int, name, display string) error {
	var st unix.Stat_t

	err := unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	if err != nil {
		return ignoreNotExist(opRemoveBeneath, display, err)
	}

	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		err := unix.Unlinkat(dirfd, name, 0)
		if errors.Is(err, unix.EBUSY) {
			// A file bind mount: unlink refuses mount points.
			err = fmt.Errorf("%w: %w", ErrMountPoint, err)
		}

		return ignoreNotExist(opRemoveBeneath, display, err)
	}

	for range removeAttempts {
		err := removeChildren(dirfd, name, display)
		if err != nil {
			return err
		}

		err = unix.Unlinkat(dirfd, name, unix.AT_REMOVEDIR)
		if !errors.Is(err, unix.ENOTEMPTY) && !errors.Is(err, unix.EEXIST) {
			return ignoreNotExist(opRemoveBeneath, display, err)
		}
	}

	return &fs.PathError{Op: opRemoveBeneath, Path: display, Err: unix.ENOTEMPTY}
}

// removeChildren removes every entry of the directory name in dirfd.
func removeChildren(dirfd int, name, display string) error {
	// NOTICE: RESOLVE_NO_XDEV makes the open fail with EXDEV when name is a
	// mount point, so the walk never descends into a mounted file system.
	// kubelet's emptyDir teardown deleted a Worktree through a bind mount;
	// see docs/ai/references/workspaces/2026-12-30-worktree-hot-mount-runtime-evidence.md.
	fd, err := openat2(dirfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0, beneathResolve)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return resolveError(opRemoveBeneath, display, err)
	}

	dir := os.NewFile(uintptr(fd), display)
	defer func() { _ = dir.Close() }()

	names, err := dir.Readdirnames(-1)
	if err != nil && !errors.Is(err, io.EOF) {
		return &fs.PathError{Op: opRemoveBeneath, Path: display, Err: err}
	}

	for _, child := range names {
		err := removeEntry(fd, child, display+"/"+child)
		if err != nil {
			return err
		}
	}

	return nil
}

func ignoreNotExist(op, display string, err error) error {
	if err == nil || errors.Is(err, unix.ENOENT) {
		return nil
	}

	return &fs.PathError{Op: op, Path: display, Err: err}
}

// isMountRoot reports whether fd is the root of a mount.
//
// Source: https://github.com/torvalds/linux/blob/v6.12/include/uapi/linux/stat.h#L199
// Reference: https://man7.org/linux/man-pages/man2/statx.2.html
// NOTICE: STATX_ATTR_MOUNT_ROOT exists since Linux 5.8. Older kernels clear
// it in stx_attributes_mask, which is reported as errors.ErrUnsupported.
func isMountRoot(fd int) (bool, error) {
	var stx unix.Statx_t

	err := unix.Statx(fd, "", unix.AT_EMPTY_PATH|unix.AT_SYMLINK_NOFOLLOW, unix.STATX_INO, &stx)
	if err != nil {
		return false, fmt.Errorf("statx: %w", err)
	}

	if stx.Attributes_mask&unix.STATX_ATTR_MOUNT_ROOT == 0 {
		return false, fmt.Errorf("statx does not report STATX_ATTR_MOUNT_ROOT (needs Linux 5.8): %w", errors.ErrUnsupported)
	}

	return stx.Attributes&unix.STATX_ATTR_MOUNT_ROOT != 0, nil
}

// cleanRel validates a path relative to a Dir and returns it cleaned.
func cleanRel(rel string) (string, error) {
	if rel == "" || path.IsAbs(rel) {
		return "", fmt.Errorf("%w: want a relative path", fs.ErrInvalid)
	}

	for part := range strings.SplitSeq(rel, "/") {
		if part == ".." {
			return "", fmt.Errorf("%w: path must not contain \"..\"", fs.ErrInvalid)
		}
	}

	return path.Clean(rel), nil
}

// openat2 opens rel relative to dirfd, retrying the EAGAIN that a concurrent
// rename or mount causes.
func openat2(dirfd int, rel string, flags uint64, mode uint32, resolve uint64) (int, error) {
	how := &unix.OpenHow{
		Flags:   flags,
		Mode:    uint64(mode),
		Resolve: resolve,
	}

	var err error
	for range openat2Attempts {
		var fd int

		fd, err = unix.Openat2(dirfd, rel, how)
		if err == nil {
			return fd, nil
		}
		if !errors.Is(err, unix.EAGAIN) && !errors.Is(err, unix.EINTR) {
			break
		}
	}

	return -1, fmt.Errorf("openat2: %w", err)
}

// resolveError maps the openat2 errors that RESOLVE_NO_SYMLINKS and
// RESOLVE_NO_XDEV cause to ErrSymlink and ErrMountPoint. cleanRel rejects
// absolute paths and "..", so EXDEV can only mean a mount crossing.
func resolveError(op, rel string, err error) error {
	switch {
	case errors.Is(err, unix.ELOOP):
		err = fmt.Errorf("%w: %w", ErrSymlink, err)
	case errors.Is(err, unix.EXDEV):
		err = fmt.Errorf("%w: %w", ErrMountPoint, err)
	}

	return &fs.PathError{Op: op, Path: rel, Err: err}
}

func procSelfFD(fd int) string {
	return "/proc/self/fd/" + strconv.Itoa(fd)
}
