//go:build !linux && !darwin

package fslayer

import "io/fs"

// NOTICE: rc-kube is also built for Windows runner images, which never
// capture layers; this keeps the package building there.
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

func statOf(fs.FileInfo) statInfo {
	return statInfo{}
}
