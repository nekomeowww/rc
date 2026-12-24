//go:build linux

package fslayer

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/sys/unix"
)

// readXattrs returns the extended attributes a layer keeps: file
// capabilities (for example on ping) and user attributes. Overlay and
// security-module attributes describe the host, not the image.
func readXattrs(path string) (map[string]string, error) {
	size, err := unix.Llistxattr(path, nil)
	if err != nil {
		if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EOPNOTSUPP) {
			return nil, nil
		}

		return nil, fmt.Errorf("list xattrs for %s: %w", path, err)
	}

	if size == 0 {
		return nil, nil
	}

	buf := make([]byte, size)

	size, err = unix.Llistxattr(path, buf)
	if err != nil {
		return nil, fmt.Errorf("read xattr names for %s: %w", path, err)
	}

	var out map[string]string

	for name := range bytes.SplitSeq(buf[:size], []byte{0}) {
		key := string(name)
		if key != "security.capability" && !strings.HasPrefix(key, "user.") {
			continue
		}

		value, err := getXattr(path, key)
		if err != nil {
			if errors.Is(err, unix.ENODATA) {
				continue
			}

			return nil, err
		}

		if out == nil {
			out = make(map[string]string)
		}

		out[key] = value
	}

	return out, nil
}

func getXattr(path, name string) (string, error) {
	size, err := unix.Lgetxattr(path, name, nil)
	if err != nil {
		return "", fmt.Errorf("size xattr %s on %s: %w", name, path, err)
	}

	buf := make([]byte, size)

	size, err = unix.Lgetxattr(path, name, buf)
	if err != nil {
		return "", fmt.Errorf("get xattr %s on %s: %w", name, path, err)
	}

	return string(buf[:size]), nil
}
