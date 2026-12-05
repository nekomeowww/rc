package envcache

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/nekomeowww/rc/enva/pkg/plan"
)

const (
	testToolKey = Key("tool-0123456789abcdef0123456789abcdef0123456789abcdef")
	testPixiKey = Key("pixi-0123456789abcdef0123456789abcdef0123456789abcdef")
)

func TestLayout(t *testing.T) {
	t.Parallel()

	t.Run("mounts tools and project environments at their key", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, "/opt/rc/tools/"+testToolKey.String(), testToolKey.MountPath())
		assert.Equal(t, "/opt/rc/envs/"+testPixiKey.String(), testPixiKey.MountPath())
		assert.Equal(t, "/opt/rc/caches/"+testPixiKey.String(), testPixiKey.CachePath())
	})

	t.Run("tags the artifact and its cache snapshot with the key", func(t *testing.T) {
		t.Parallel()

		repository := "registry.example.com/tenants/tenant-a/envs"
		assert.Equal(t, repository+":"+testPixiKey.String(), testPixiKey.ImageRef(repository))
		assert.Equal(t, repository+":"+testPixiKey.String()+".cache", testPixiKey.CacheImageRef(repository))
	})

	t.Run("labels an artifact with its key and unit", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, map[string]string{
			LabelSchema:    SchemaVersion,
			LabelKey:       testPixiKey.String(),
			LabelLayer:     "3",
			LabelKind:      "pixi",
			LabelName:      "cuda",
			LabelProject:   "github.com/example/app",
			LabelDir:       "crates/a",
			LabelMountPath: testPixiKey.MountPath(),
		}, NewImageLabels(plan.Unit{
			Kind: plan.UnitKindPixi,
			Dir:  "crates/a",
			Name: "cuda",
		}, testPixiKey, testScope()))

		assert.Equal(t, map[string]string{
			LabelSchema:    SchemaVersion,
			LabelKey:       testToolKey.String(),
			LabelLayer:     "2",
			LabelKind:      "tool",
			LabelName:      testNode,
			LabelVersion:   testNodeVersion,
			LabelMountPath: testToolKey.MountPath(),
		}, NewImageLabels(plan.Unit{
			Kind:    plan.UnitKindTool,
			Name:    testNode,
			Version: testNodeVersion,
		}, testToolKey, testScope()), "a shared tool names no project")
	})
}
