//go:build linux

package fslayer

import (
	"io/fs"
	"syscall"

	"golang.org/x/sys/unix"
)

type statInfo struct {
	uid      uint32
	gid      uint32
	ctimeNs  int64
	dev      uint64
	ino      uint64
	nlink    uint64
	devMajor int64
	devMinor int64
}

func statOf(info fs.FileInfo) statInfo {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return statInfo{}
	}

	return statInfo{
		uid:      st.Uid,
		gid:      st.Gid,
		ctimeNs:  st.Ctim.Nano(),
		dev:      uint64(st.Dev), //nolint:unconvert // Dev is uint32 on some architectures.
		ino:      st.Ino,
		nlink:    uint64(st.Nlink),                   //nolint:unconvert // Nlink is uint32 on arm64.
		devMajor: int64(unix.Major(uint64(st.Rdev))), //nolint:unconvert // Rdev is uint32 on some architectures.
		devMinor: int64(unix.Minor(uint64(st.Rdev))), //nolint:unconvert // Rdev is uint32 on some architectures.
	}
}
