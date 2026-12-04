// Package step defines the shell step, the unit of work the in-place
// builder runs. The builder turns Dev Container Features and run layers
// into steps itself; its subpackages that know how to install something,
// a system package manager (syspkg) or an overlay toolchain (overlays),
// return steps too. The builder adds the build environment and runs them.
//
// It is a leaf package so those subpackages and the builder can share the
// type without an import cycle; EnvSpec and devcontainer models stay free
// of execution concepts.
package step

// Step is one step the builder runs: a shell step the in-place builder
// runs as root in the build's own root filesystem, or a step Apply runs on
// the current host.
type Step struct {
	Name   string
	Script string
	// Args, when set, is a command run directly with no shell instead of
	// Script, so the step runs the same on every OS.
	Args []string
	// Dir is the working directory of the step; the runner picks one when
	// it is empty.
	Dir string
	// Env holds the variables the step sets on top of the build environment,
	// including resolved secret values, which are never written to disk.
	Env map[string]string
}
