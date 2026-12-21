package fixtures

import "errors"

type GoodVolumeMode string

const (
	GoodVolumeFilesystem GoodVolumeMode = "Filesystem"
	GoodVolumeBlock      GoodVolumeMode = "Block"
)

type GoodStorageDefaults struct {
	VolumeMode       GoodVolumeMode
	StorageClassName string
}

type GoodStorageSpec struct {
	VolumeMode       *GoodVolumeMode
	StorageClassName *string
}

type GoodExistingPVC struct {
	VolumeMode       *GoodVolumeMode
	StorageClassName *string
}

var ErrGoodVolumeClaimSpecChanged = errors.New("volume claim spec changed")

func validateGoodExistingPVC(existing *GoodExistingPVC, desired GoodStorageSpec) error {
	// Only reject when the user explicitly requested a conflicting immutable VolumeMode.
	if desired.VolumeMode != nil && existing.VolumeMode != nil && *existing.VolumeMode != *desired.VolumeMode {
		return ErrGoodVolumeClaimSpecChanged
	}
	if desired.StorageClassName != nil && *desired.StorageClassName != "" &&
		existing.StorageClassName != nil && *existing.StorageClassName != *desired.StorageClassName {
		return ErrGoodVolumeClaimSpecChanged
	}
	return nil
}

func useGoodBlockMountForExistingPVC(existing *GoodExistingPVC, defaults GoodStorageDefaults) bool {
	if existing != nil && existing.VolumeMode != nil {
		return *existing.VolumeMode == GoodVolumeBlock
	}
	return defaults.VolumeMode == GoodVolumeBlock
}
