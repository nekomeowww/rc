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

// Package moduletest builds fake Pods for the Probes of Modules outside
// package module: a temporary root directory and a Kernel that answers from
// tables, plus presets for the host facts each Docker and GPU mode needs.
package moduletest

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/rckube/module"
)

// Source: https://github.com/torvalds/linux/blob/v6.12/include/uapi/linux/magic.h#L71
// NOTICE: CGROUP2_SUPER_MAGIC, the statfs(2) f_type of a cgroup v2 mount;
// package module checks the same value.
const cgroup2SuperMagic = 0x63677270

// Capability sets for /proc/self/status. CapEff of PrivilegedCapabilities
// holds CAP_SYS_ADMIN; DefaultCapabilities is the runc default set without
// it.
const (
	PrivilegedCapabilities = "000001ffffffffff"
	DefaultCapabilities    = "00000000a80425fb"
)

// Kernel answers module.Kernel calls. Stat reports Nodes by in-Pod path and
// falls back to the real file under the root.
type Kernel struct {
	root  string
	nodes map[string]module.Node

	// Magic is what FilesystemMagic returns.
	Magic int64
	// UserNamespaceErr is what CreateUserNamespace returns.
	UserNamespaceErr error
}

// Stat implements module.Kernel.
func (k *Kernel) Stat(path string) (module.Node, error) {
	if node, ok := k.nodes[k.abs(path)]; ok {
		return node, nil
	}

	info, err := os.Stat(path)
	if err != nil {
		return module.Node{}, fmt.Errorf("stat %s: %w", path, err)
	}

	if info.IsDir() {
		return module.Node{Type: module.NodeTypeDirectory}, nil
	}

	return module.Node{Type: module.NodeTypeRegular, Size: info.Size()}, nil
}

// FilesystemMagic implements module.Kernel.
func (k *Kernel) FilesystemMagic(string) (int64, error) { return k.Magic, nil }

// OpenReadWrite implements module.Kernel.
func (k *Kernel) OpenReadWrite(string) error { return nil }

// KVMAPIVersion implements module.Kernel.
func (k *Kernel) KVMAPIVersion(string) (int, error) { return 0, fs.ErrNotExist }

// CreateUserNamespace implements module.Kernel.
func (k *Kernel) CreateUserNamespace(context.Context) error { return k.UserNamespaceErr }

func (k *Kernel) abs(path string) string {
	rel, err := filepath.Rel(k.root, path)
	if err != nil {
		return path
	}

	return "/" + filepath.ToSlash(rel)
}

// Pod is a fake Pod: a temporary root directory, its Kernel, and the
// environment the Probes read.
type Pod struct {
	t       *testing.T
	Root    string
	Kernel  *Kernel
	Environ []string
}

// NewPod returns an empty fake Pod.
func NewPod(t *testing.T) *Pod {
	t.Helper()

	root := t.TempDir()

	return &Pod{
		t:      t,
		Root:   root,
		Kernel: &Kernel{root: root, nodes: make(map[string]module.Node)},
	}
}

// File writes content at the in-Pod path abs.
func (p *Pod) File(abs, content string) *Pod {
	p.t.Helper()

	full := filepath.Join(p.Root, filepath.FromSlash(strings.TrimPrefix(abs, "/")))
	require.NoError(p.t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(p.t, os.WriteFile(full, []byte(content), 0o644))

	return p
}

// CharDevice creates a placeholder at abs that Stat reports as a character
// device.
func (p *Pod) CharDevice(abs string, major, minor uint32) *Pod {
	p.t.Helper()

	p.File(abs, "")
	p.Kernel.nodes[abs] = module.Node{Type: module.NodeTypeCharDevice, Major: major, Minor: minor}

	return p
}

// CgroupV2 adds a writable cgroup v2 namespace with controllers.
func (p *Pod) CgroupV2() *Pod {
	p.Kernel.Magic = cgroup2SuperMagic

	return p.File("/proc/self/cgroup", "0::/\n").
		File("/sys/fs/cgroup/cgroup.controllers", "cpuset cpu io memory pids\n").
		File("/sys/fs/cgroup/cgroup.subtree_control", "\n")
}

// Capabilities writes /proc/self/status with the effective set effective.
func (p *Pod) Capabilities(effective string) *Pod {
	return p.File("/proc/self/status", "Name:\trc-kube\nCapInh:\t0000000000000000\nCapPrm:\t"+effective+
		"\nCapEff:\t"+effective+"\nCapBnd:\t"+effective+"\nCapAmb:\t0000000000000000\n")
}

// NVIDIA adds one GPU node with the control and UVM nodes.
func (p *Pod) NVIDIA() *Pod {
	return p.CharDevice("/dev/nvidia0", 195, 0).
		CharDevice("/dev/nvidiactl", 195, 255).
		CharDevice("/dev/nvidia-uvm", 510, 0)
}

// Host returns the Probe Host of the fake Pod. The Probes check Linux
// interfaces and the fake answers them on any build machine, so the Host
// reports Linux.
func (p *Pod) Host() *module.Host {
	return module.NewHost(
		module.WithRoot(p.Root),
		module.WithEnviron(p.Environ),
		module.WithKernel(p.Kernel),
		module.WithOS("linux"),
	)
}
