// Package step defines the shell step, the unit of work the in-place
// builder runs. Packages that know how to install something, such as a Dev
// Container Feature, a system package manager, or an overlay toolchain,
// return steps; the builder adds the build environment and runs them.
package step

// Step is one shell step the in-place builder runs as root in the build's
// own root filesystem.
type Step struct {
	Name   string
	Script string
	// Env holds the variables the step sets on top of the build environment,
	// including resolved secret values, which are never written to disk.
	Env map[string]string
}
