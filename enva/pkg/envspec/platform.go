package envspec

import (
	"errors"

	ocispecs "github.com/opencontainers/image-spec/specs-go/v1"
)

// PlatformSpec identifies the target OS, CPU architecture, and optional ABI/GPU constraints.
//
// NOTICE: this is not ocispecs.Platform because EnvSpec names the CPU field
// arch, not architecture, and adds libc and CUDA constraints. Use OCI to
// get the OCI form.
type PlatformSpec struct {
	OS            OS     `json:"os" yaml:"os"`
	Arch          Arch   `json:"arch" yaml:"arch"`
	Libc          string `json:"libc,omitempty" yaml:"libc,omitempty"`
	CUDADriverMin string `json:"cudaDriverMin,omitempty" yaml:"cudaDriverMin,omitempty"`
}

// OCI returns the OCI image platform of p, which carries only OS and architecture.
func (p PlatformSpec) OCI() ocispecs.Platform {
	return ocispecs.Platform{
		OS:           p.OS.String(),
		Architecture: p.Arch.String(),
	}
}

func (p PlatformSpec) validate(at fieldPath) error {
	var errs []error
	if !p.OS.Valid() {
		errs = append(errs, enumError(at.Field("os"), osValues, p.OS))
	}
	if !p.Arch.Valid() {
		errs = append(errs, enumError(at.Field("arch"), archValues, p.Arch))
	}

	return errors.Join(errs...)
}
