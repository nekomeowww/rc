package envcache

import (
	"path"
	"strconv"

	"github.com/nekomeowww/rc/enva/pkg/plan"
)

const (
	// ToolsDir holds the toolchain artifacts, plan.UnitKindTool, by key.
	ToolsDir = "/opt/rc/tools"
	// EnvsDir holds the project environment artifacts by key.
	EnvsDir = "/opt/rc/envs"
	// CachesDir holds the writable copies of cache snapshots by key.
	CachesDir = "/opt/rc/caches"
	// cacheTagSuffix tags the cache snapshot of an artifact.
	cacheTagSuffix = ".cache"
)

// SchemaVersion is the version of the artifact layout LabelSchema names.
const SchemaVersion = "v1"

// The labels of an artifact image. They describe the artifact for whoever
// lists the registry; the key alone decides whether an artifact is reused.
const (
	// LabelSchema is the version of the artifact layout, SchemaVersion.
	LabelSchema = "io.ayaka.rc.environment.schema"
	// LabelKey is the artifact's key.
	LabelKey = "io.ayaka.rc.environment.key"
	// LabelLayer is the cache layer of the unit, "2" or "3".
	LabelLayer = "io.ayaka.rc.environment.layer"
	// LabelKind is the kind of the unit, such as "pixi".
	LabelKind = "io.ayaka.rc.environment.kind"
	// LabelName is the tool, or the pixi environment, of the unit.
	LabelName = "io.ayaka.rc.environment.name"
	// LabelVersion is the version of a tool unit.
	LabelVersion = "io.ayaka.rc.environment.version"
	// LabelProject is the repository of a unit that belongs to a project.
	LabelProject = "io.ayaka.rc.environment.project"
	// LabelDir is the project directory of such a unit.
	LabelDir = "io.ayaka.rc.environment.dir"
	// LabelMountPath is where the artifact is installed and mounted.
	LabelMountPath = "io.ayaka.rc.environment.mount-path"
)

// MountPath returns where the artifact of k is installed and where
// Workspaces mount it: ToolsDir or EnvsDir, then the key.
func (k Key) MountPath() string {
	if k.Kind() == plan.UnitKindTool {
		return path.Join(ToolsDir, k.String())
	}

	return path.Join(EnvsDir, k.String())
}

// CachePath returns where a Workspace keeps the writable copy of the cache
// snapshot of k, and where the install keeps its cache.
//
// NOTICE: an install hard-links from its cache only when MountPath and
// CachePath are on one filesystem, so a builder mounts one volume at the
// parent of ToolsDir, EnvsDir, and CachesDir.
func (k Key) CachePath() string {
	return path.Join(CachesDir, k.String())
}

// ImageRef returns the reference of the artifact of k in repository, such
// as "registry.example.com/envs:pixi-0123...".
func (k Key) ImageRef(repository string) string {
	return repository + ":" + k.String()
}

// CacheImageRef returns the reference of the cache snapshot of k in
// repository.
func (k Key) CacheImageRef(repository string) string {
	return k.ImageRef(repository) + cacheTagSuffix
}

// NewImageLabels returns the labels of the artifact of u, keyed k for
// scope.
func NewImageLabels(u plan.Unit, k Key, scope Scope) map[string]string {
	labels := map[string]string{
		LabelSchema:    SchemaVersion,
		LabelKey:       k.String(),
		LabelLayer:     strconv.Itoa(k.Layer()),
		LabelKind:      u.Kind.String(),
		LabelMountPath: k.MountPath(),
	}
	if u.Name != "" {
		labels[LabelName] = u.Name
	}
	if u.Version != "" {
		labels[LabelVersion] = u.Version
	}
	if u.Kind != plan.UnitKindTool || u.ProjectScoped {
		labels[LabelProject] = scope.Repository
		if u.Dir != "" {
			labels[LabelDir] = u.Dir
		}
	}

	return labels
}
