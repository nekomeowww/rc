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

// Package module is the rc-kube Module contract: the Module interfaces and
// registration table (module.go), the Runner that orders, starts, reports,
// and stops the Modules of one container (runner.go), the Host boundary that
// Probes read, and the Probe catalogue that checks what a RuntimeDefinition
// claims against what the Pod really has.
// See docs/ai/references/workspaces/2026-12-25-pod-modules-design.md,
// sections 3 to 5.
package module

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ErrUnsupportedOS is returned by a Kernel or a Probe on an operating system
// where the check has no meaning, for example a Linux device node on Windows.
var ErrUnsupportedOS = errors.New("not supported on " + runtime.GOOS)

// ErrDenied marks a Kernel error that means the kernel or a security policy
// refused the operation, as opposed to a probe that could not run.
var ErrDenied = errors.New("denied")

// NodeType classifies a file the way stat(2) does.
type NodeType string

const (
	NodeTypeCharDevice  NodeType = "CharDevice"
	NodeTypeBlockDevice NodeType = "BlockDevice"
	NodeTypeSocket      NodeType = "Socket"
	NodeTypeDirectory   NodeType = "Directory"
	NodeTypeRegular     NodeType = "Regular"
	NodeTypeOther       NodeType = "Other"
)

// Node is what stat(2) reports about one path. Major and Minor are set only
// for device nodes.
type Node struct {
	Type  NodeType
	Major uint32
	Minor uint32
	// Size is the file size for regular files.
	Size int64
}

// Kernel holds the checks a fake root directory cannot answer: device node
// types, filesystem magic numbers, opening a device, an ioctl, and creating a
// user namespace. Paths are absolute host paths, already joined with the
// Host root.
type Kernel interface {
	// Stat reports the type of path. It follows symlinks, like stat(2).
	Stat(path string) (Node, error)
	// FilesystemMagic returns statfs(2) f_type for the filesystem that holds
	// path.
	FilesystemMagic(path string) (int64, error)
	// OpenReadWrite opens path for reading and writing and closes it again.
	OpenReadWrite(path string) error
	// KVMAPIVersion opens the KVM device at path and returns the result of
	// the KVM_GET_API_VERSION ioctl.
	KVMAPIVersion(path string) (int, error)
	// CreateUserNamespace starts a short-lived child process in a new user
	// namespace. An error wrapping ErrDenied means the kernel or a security
	// policy refused it.
	CreateUserNamespace(ctx context.Context) error
}

// Host is the injected boundary for Probes: the filesystem root ("/" in a
// Pod), the environment, and the Kernel. Tests point the root at a temporary
// directory and replace the Kernel.
//
// NOTICE: the design calls the Module host NewHost. The Module host is Runner
// (runner.go) instead, so Host keeps meaning what the Probes read, and
// Supervisor keeps meaning the process supervisor.
type Host struct {
	root    string
	environ []string
	kernel  Kernel
	goos    string
}

// HostOption configures NewHost.
type HostOption func(*hostOptions)

type hostOptions struct {
	root    string
	environ []string
	kernel  Kernel
	goos    string
}

// WithRoot sets the filesystem root the Probes read. The default is "/".
func WithRoot(root string) HostOption {
	return func(o *hostOptions) { o.root = root }
}

// WithEnviron sets the environment the Probes read. The default is
// os.Environ().
func WithEnviron(environ []string) HostOption {
	return func(o *hostOptions) { o.environ = environ }
}

// WithKernel replaces the Kernel. The default is the running kernel.
func WithKernel(kernel Kernel) HostOption {
	return func(o *hostOptions) { o.kernel = kernel }
}

// WithOS sets the operating system the Probes assume. The default is
// runtime.GOOS. Tests that answer every check from a fake root and Kernel
// use "linux" to run the Linux Probes on any build machine.
func WithOS(goos string) HostOption {
	return func(o *hostOptions) { o.goos = goos }
}

// NewHost returns a Host for the running process, changed by opts.
func NewHost(opts ...HostOption) *Host {
	options := hostOptions{root: "/", goos: runtime.GOOS}
	for _, opt := range opts {
		opt(&options)
	}

	if options.environ == nil {
		options.environ = os.Environ()
	}

	if options.kernel == nil {
		options.kernel = newSystemKernel()
	}

	return &Host{
		root:    options.root,
		environ: options.environ,
		kernel:  options.kernel,
		goos:    options.goos,
	}
}

// Root returns the filesystem root the Probes read.
func (h *Host) Root() string { return h.root }

// Environ returns the environment the Probes read.
func (h *Host) Environ() []string { return h.environ }

// Kernel returns the Kernel the Probes call.
func (h *Host) Kernel() Kernel { return h.kernel }

// path joins an absolute in-Pod path such as "/dev/kvm" with the root.
func (h *Host) path(abs string) string {
	return filepath.Join(h.root, filepath.FromSlash(strings.TrimPrefix(abs, "/")))
}

// readFile reads an absolute in-Pod path under the root.
func (h *Host) readFile(abs string) ([]byte, error) {
	data, err := os.ReadFile(h.path(abs))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", abs, err)
	}

	return data, nil
}
