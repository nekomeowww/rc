package feature

import (
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"testing"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/devcontainer"
	"github.com/nekomeowww/rc/enva/pkg/encoding/tar"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

const (
	testFeatureGoRef     = "registry.example.com/features/go:1"
	testFeatureCommonRef = "registry.example.com/features/common-utils:2"
	testOptVersion       = "version"
	testInstallScript    = "install.sh"
)

func TestFetch(t *testing.T) {
	t.Parallel()

	t.Run("fetches plain and gzipped tars in install order", func(t *testing.T) {
		t.Parallel()

		goTar := featureTar(t, false, map[string]string{
			devcontainer.FeatureMetadataFile: `{
				"id": "go",
				"version": "1.0.0",
				"installsAfter": ["registry.example.com/features/common-utils"]
			}`,
			testInstallScript: "#!/bin/sh\necho installing go\n",
		}) // Uncompressed POSIX tar (matches real Dev Container Feature OCI blobs)
		commonTar := featureTar(t, true, map[string]string{
			devcontainer.FeatureMetadataFile: `{"id": "common-utils", "version": "2.0.0"}`,
			testInstallScript:                "#!/bin/sh\necho installing common-utils\n",
		}) // Gzipped tar also supported

		fakeReg := fakeLayers{
			testFeatureGoRef:     goTar,
			testFeatureCommonRef: commonTar,
		}

		prepared, err := Fetch(
			context.Background(),
			fakeReg,
			[]envspec.DevContainerFeature{
				{
					Ref: testFeatureGoRef,
					With: map[string]envspec.OptionValue{
						testOptVersion: envspec.NewStringOption("1.24.2"),
					},
				},
				{
					Ref: testFeatureCommonRef,
				},
			},
			t.TempDir(),
		)
		require.NoError(t, err)
		require.Len(t, prepared, 2)
		assert.Equal(t, "common-utils", prepared[0].Metadata.ID)
		assert.Equal(t, "go", prepared[1].Metadata.ID)
		assert.Equal(t, map[string]any{
			testOptVersion: "1.24.2",
		}, prepared[1].Options)
		assert.Equal(t, digestOf(t, goTar), prepared[1].Digest)
	})

	t.Run("leaves nothing behind for a broken layer", func(t *testing.T) {
		t.Parallel()

		cacheDir := t.TempDir()
		_, err := Fetch(
			context.Background(),
			fakeLayers{
				testFeatureGoRef: []byte("not a tar archive, but long enough to read a header from"),
			},
			[]envspec.DevContainerFeature{
				{
					Ref: testFeatureGoRef,
				},
			},
			cacheDir,
		)
		require.Error(t, err)

		entries, err := os.ReadDir(cacheDir)
		require.NoError(t, err)
		assert.Empty(t, entries)
	})
}

// featureTar returns a tar archive of files, gzipped when compress is set.
func featureTar(t *testing.T, compress bool, files map[string]string) []byte {
	t.Helper()

	var buf bytes.Buffer
	if !compress {
		require.NoError(t, tar.WriteFiles(&buf, files))
		return buf.Bytes()
	}

	gzw := gzip.NewWriter(&buf)
	require.NoError(t, tar.WriteFiles(gzw, files))
	require.NoError(t, gzw.Close())

	return buf.Bytes()
}

// fakeLayers serves the layer of each feature ref.
type fakeLayers map[string][]byte

func (f fakeLayers) PullLayer(_ context.Context, ref string, mediaType types.MediaType) (v1.Layer, error) {
	blob, ok := f[ref]
	if !ok {
		return nil, assert.AnError
	}

	return static.NewLayer(blob, mediaType), nil
}

func digestOf(t *testing.T, blob []byte) string {
	t.Helper()

	digest, err := static.NewLayer(blob, devcontainer.FeatureLayerMediaType).Digest()
	require.NoError(t, err)

	return digest.String()
}
