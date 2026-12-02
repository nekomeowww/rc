//go:build darwin

package fslayer

import (
	"io/fs"
	"syscall"

	"golang.org/x/sys/unix"
)

// NOTICE: darwin support exists so the package builds and its tests run on
// developer machines; layers are only captured inside Linux build Pods.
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
		ctimeNs:  st.Ctimespec.Nano(),
		dev:      uint64(st.Dev),
		ino:      st.Ino,
		nlink:    uint64(st.Nlink),
		devMajor: int64(unix.Major(uint64(st.Rdev))),
		devMinor: int64(unix.Minor(uint64(st.Rdev))),
	}
}
