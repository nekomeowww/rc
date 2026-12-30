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

	"github.com/nekomeowww/rc/internal/managerconfig"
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
	HotMounts           bool
}

// AddFlags binds the Workspace runtime and image flags onto fs.
func (o *RuntimeOptions) AddFlags(fs *pflag.FlagSet) {
	defaults := managerconfig.DefaultRuntimeConfig()

	fs.StringVar(&o.RunnerImage, "runner-image", defaults.RunnerImage,
		"The image used by Repository and Worktree Jobs and blank Workspace runtimes.")
	fs.StringVar(&o.WindowsRunnerImage, "windows-runner-image", defaults.WindowsRunnerImage,
		"Default Windows Workspace image, used when spec.image is omitted.")
	fs.StringVar(&o.DarwinRunnerImage, "darwin-runner-image", defaults.DarwinRunnerImage,
		"Default macOS-vz Workspace VM image, used when spec.image is omitted.")
	fs.StringVar(&o.DarwinWorkspaceRoot, "darwin-workspace-root", defaults.DarwinWorkspaceRoot,
		"Absolute host directory root shared into persistent Darwin Workspaces.")
	fs.StringVar(&o.LXCFSDir, "lxcfs-dir", defaults.LXCFSDir,
		"Host directory where LXCFS serves its proc files, for example /var/lib/lxcfs. "+
			"Linux Workspace runtime Pods bind-mount these files. Empty disables LXCFS.")
	fs.StringVar(&o.RCKubeImage, "rc-kube-image", defaults.RCKubeImage,
		"The image that provides rc-kube and tini to Linux Workspace and WorkspaceEnvironment runtime Pods. "+
			"Empty selects the default, the official image of this controller version.")
	fs.StringVar(&o.EnvToolsImage, "env-tools-image", defaults.EnvToolsImage,
		"The image that provides pixi, proto, and a CA bundle under /opt/rc/env-tools "+
			"to Linux WorkspaceEnvironment build Pods. "+
			"Empty selects the default, the official image of this controller version.")
	fs.BoolVar(&o.PodLevelResources, "enable-pod-level-resources", false,
		"Place Linux Workspace CPU and memory requests/limits on pod.spec.resources (KEP-2837, K8s 1.34+) "+
			"so runtime and DinD sidecar containers share one elastic cgroup pool instead of static splitting.")
	fs.BoolVar(&o.HotMounts, "enable-hot-mounts", false,
		"Add the hot-mount bus of rc-node to Linux Workspace Pods whose runtime supports Worktree hot mounts. "+
			"Enable it only when rc-node runs on every node that runs Linux Workspaces; "+
			"otherwise Worktree mounts are static Pod volumes.")
}
