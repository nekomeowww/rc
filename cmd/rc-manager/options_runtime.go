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

package main

import (
	"github.com/spf13/pflag"

	"github.com/nekomeowww/rc/internal/version"
)

// RuntimeOptions configures default Workspace runner images, rc-kube/env-tools
// injection images, Darwin host storage root, and LXCFS mounts.
type RuntimeOptions struct {
	RunnerImage         string
	WindowsRunnerImage  string
	DarwinRunnerImage   string
	DarwinWorkspaceRoot string
	LXCFSDir            string
	RCKubeImage         string
	EnvToolsImage       string
	PodLevelResources   bool
	BuiltinRCKube       bool
}

// AddFlags binds the Workspace runtime and image flags onto fs.
func (o *RuntimeOptions) AddFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.RunnerImage, "runner-image", "ghcr.io/nekomeowww/rc/runner:latest",
		"The image used by Repository and Worktree Jobs and blank Workspace runtimes.")
	fs.StringVar(&o.WindowsRunnerImage, "windows-runner-image", "",
		"Default Windows Workspace image, used when spec.image is omitted.")
	fs.StringVar(&o.DarwinRunnerImage, "darwin-runner-image", "",
		"Default macOS-vz Workspace VM image, used when spec.image is omitted.")
	fs.StringVar(&o.DarwinWorkspaceRoot, "darwin-workspace-root", "",
		"Absolute host directory root shared into persistent Darwin Workspaces.")
	fs.StringVar(&o.LXCFSDir, "lxcfs-dir", "",
		"Host directory where LXCFS serves its proc files, for example /var/lib/lxcfs. "+
			"Linux Workspace runtime Pods bind-mount these files. Empty disables LXCFS.")
	fs.StringVar(&o.RCKubeImage, "rc-kube-image", version.DefaultRCKubeImage(),
		"The image that provides rc-kube and tini to Linux Workspace and WorkspaceEnvironment runtime Pods. "+
			"Empty selects the default, the official image of this controller version.")
	fs.StringVar(&o.EnvToolsImage, "env-tools-image", version.DefaultEnvToolsImage(),
		"The image that provides pixi, proto, and a CA bundle under /opt/rc/env-tools "+
			"to Linux WorkspaceEnvironment build Pods. "+
			"Empty selects the default, the official image of this controller version.")
	fs.BoolVar(&o.PodLevelResources, "enable-pod-level-resources", false,
		"Place Linux Workspace CPU and memory requests/limits on pod.spec.resources (KEP-2837, K8s 1.34+) "+
			"so runtime and DinD sidecar containers share one elastic cgroup pool instead of static splitting.")
	fs.BoolVar(&o.BuiltinRCKube, "use-builtin-rc-kube", false,
		"Use the rc-kube binary baked into the Linux Workspace runner image (/usr/local/bin/rc-kube) "+
			"and skip the rc-kube-install initContainer when compatible (non-block home volume, non-lazy Docker sidecar, "+
			"and runner-image initializers).")
}
