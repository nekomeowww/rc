//go:build !linux && !darwin

package fslayer

import "io/fs"

// NOTICE: this stub keeps the package building outside Linux and darwin;
// layers are only captured inside Linux build Pods. rc-kube's Windows build
// (`make build-windows`) no longer reaches it, since rc-kube imports only
// envspec from this module. Remove when: envbuild stops building for
// other platforms.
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
