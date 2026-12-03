package envspec

// SystemLayerKind is what a SystemLayer installs: a Dev Container Feature or
// a shell script. It is derived from the fields a layer sets, see
// SystemLayer.Kind, and never decoded.
type SystemLayerKind string

const (
	// SystemLayerKindFeature installs a Dev Container Feature.
	SystemLayerKindFeature SystemLayerKind = "feature"
	// SystemLayerKindRun runs a shell script.
	SystemLayerKindRun SystemLayerKind = "run"
)

// String returns the system layer kind name.
func (k SystemLayerKind) String() string {
	return string(k)
}
