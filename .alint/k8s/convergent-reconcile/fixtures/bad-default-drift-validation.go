package fixtures

import "errors"

type VolumeMode string

const (
	VolumeFilesystem VolumeMode = "Filesystem"
	VolumeBlock      VolumeMode = "Block"
)

type StorageDefaults struct {
	VolumeMode       VolumeMode
	StorageClassName string
}

type StorageSpec struct {
	VolumeMode       *VolumeMode
	StorageClassName *string
}

type ExistingPVC struct {
	VolumeMode       *VolumeMode
	StorageClassName *string
}

var ErrVolumeClaimSpecChanged = errors.New("volume claim spec changed")

func validateExistingPVC(existing *ExistingPVC, desired StorageSpec, defaults StorageDefaults) error {
	effectiveMode := defaults.VolumeMode
	if desired.VolumeMode != nil {
		effectiveMode = *desired.VolumeMode
	}

	// alint-expect: compares existing PVC VolumeMode against cluster default when desired.VolumeMode is unset
	if existing.VolumeMode != nil && *existing.VolumeMode != effectiveMode {
		return ErrVolumeClaimSpecChanged
	}
	return nil
}

func useBlockMountForExistingPVC(existing *ExistingPVC, defaults StorageDefaults) bool {
	// alint-expect: ignores existing PVC's observed VolumeMode and relies on cluster default when reusing it
	_ = existing
	return defaults.VolumeMode == VolumeBlock
}
