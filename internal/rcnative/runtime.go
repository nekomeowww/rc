// Package rcnative describes the filesystem and local endpoint of the current
// rc-kube binary. It deliberately has no Kubernetes dependencies.
package rcnative

import (
	"os"
	"path/filepath"
)

const (
	// ProfileName is the login shell profile rc-kube installs next to itself.
	ProfileName = "profile.sh"
	// ProfilePath is where Linux runtime Pods mount ProfileName. Login shells
	// of most images source /etc/profile.d, and the zz- prefix runs it after
	// the image's own scripts, which may reset PATH.
	ProfilePath = "/etc/profile.d/zz-rc-env.sh"
	// LinuxRun is the runtime directory of rc-kube in Linux runtime Pods.
	LinuxRun = "/run/rc"
)

// Runtime is the native rc-kube layout selected at compile time.
type Runtime struct {
	Home      string
	Workspace string
	Run       string
	Endpoint  string
}

// Current returns the layout for the operating system running this binary.
func Current() Runtime { return current() }

// HomeDir returns $HOME, or the native home when HOME is unset or "/". A
// container user without a passwd entry gets HOME=/, which is no place to
// write dotfiles or caches.
func HomeDir() string {
	if home := os.Getenv("HOME"); home != "" && home != "/" {
		return home
	}

	return Current().Home
}

// StateDirectory contains durable process state and transcripts.
func (runtime Runtime) StateDirectory() string {
	return filepath.Join(runtime.Home, ".rc", "processes")
}

// ScriptCommand constructs the native shell command for one lifecycle script.
func (runtime Runtime) ScriptCommand(script string) []string { return scriptCommand(script) }
