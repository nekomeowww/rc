//go:build linux

package fslayer

import (
	"bytes"
	"errors"
	"strings"

	"golang.org/x/sys/unix"
)

// readXattrs returns the extended attributes a layer keeps: file
// capabilities (for example on ping) and user attributes. Overlay and
// security-module attributes describe the host, not the image.
func readXattrs(p string) (map[string]string, error) {
	size, err := unix.Llistxattr(p, nil)
	if err != nil {
		if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EOPNOTSUPP) {
			return nil, nil
		}
		return nil, err
	}
	if size == 0 {
		return nil, nil
	}

	buf := make([]byte, size)
	size, err = unix.Llistxattr(p, buf)
	if err != nil {
		return nil, err
	}

	var out map[string]string
	for name := range bytes.SplitSeq(buf[:size], []byte{0}) {
		key := string(name)
		if key != "security.capability" && !strings.HasPrefix(key, "user.") {
			continue
		}
		value, err := getXattr(p, key)
		if err != nil {
			if errors.Is(err, unix.ENODATA) {
				continue
			}
			return nil, err
		}
		if out == nil {
			out = map[string]string{}
		}
		out[key] = value
	}

	return out, nil
}

func getXattr(p, name string) (string, error) {
	size, err := unix.Lgetxattr(p, name, nil)
	if err != nil {
		return "", err
	}
	buf := make([]byte, size)
	size, err = unix.Lgetxattr(p, name, buf)
	if err != nil {
		return "", err
	}

	return string(buf[:size]), nil
}
