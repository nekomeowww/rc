package feature

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/envbuild/pkg/devcontainer"
	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

const (
	testBaseDigest       = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	testHitDigest        = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	testFeatureGoRef     = "registry.example.com/features/go:1"
	testFeatureCommonRef = "registry.example.com/features/common-utils:2"
	testOptVersion       = "version"
	testInstallScript    = "install.sh"
)

func TestSort(t *testing.T) {
	t.Run("orders prepared features with their digest and directory", func(t *testing.T) {
		input := []Prepared{
			{
				Feature: devcontainer.Feature{
					Ref: testFeatureGoRef,
					Metadata: &devcontainer.FeatureMetadata{
						ID: "go",
						InstallsAfter: []string{
							"registry.example.com/features/common-utils",
						},
					},
				},
				Digest: testBaseDigest,
				Dir:    "/scratch/go",
			},
			{
				Feature: devcontainer.Feature{
					Ref: testFeatureCommonRef,
					Metadata: &devcontainer.FeatureMetadata{
						ID: "common-utils",
					},
				},
				Digest: testHitDigest,
				Dir:    "/scratch/common-utils",
			},
		}

		sorted, err := Sort(input)
		require.NoError(t, err)
		assert.Equal(t, []Prepared{
			input[1],
			input[0],
		}, sorted)
	})

	t.Run("fails on a cycle", func(t *testing.T) {
		input := []Prepared{
			{
				Feature: devcontainer.Feature{
					Ref: "registry.example.com/features/a:1",
					Metadata: &devcontainer.FeatureMetadata{
						ID:            "a",
						InstallsAfter: []string{"registry.example.com/features/b:1"},
					},
				},
			},
			{
				Feature: devcontainer.Feature{
					Ref: "registry.example.com/features/b:1",
					Metadata: &devcontainer.FeatureMetadata{
						ID:            "b",
						InstallsAfter: []string{"registry.example.com/features/a:1"},
					},
				},
			},
		}

		_, err := Sort(input)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cyclic")
	})
}

func TestPrefetch(t *testing.T) {
	t.Run("fetches plain and gzipped tars in install order", func(t *testing.T) {
		goTar := buildTestTar(t, []struct {
			name     string
			body     string
			mode     int64
			typeflag byte
			linkname string
			uid      int
			gid      int
		}{
			{
				name: devcontainer.FeatureMetadataFile,
				body: `{
					"id": "go",
					"version": "1.0.0",
					"installsAfter": ["registry.example.com/features/common-utils"]
				}`,
				mode: 0o644,
			},
			{
				name: testInstallScript,
				body: "#!/bin/sh\necho installing go\n",
				mode: 0o755,
			},
		}, false) // Uncompressed POSIX tar (matches real Dev Container Feature OCI blobs)

		commonTar := buildTestTar(t, []struct {
			name     string
			body     string
			mode     int64
			typeflag byte
			linkname string
			uid      int
			gid      int
		}{
			{
				name: devcontainer.FeatureMetadataFile,
				body: `{"id": "common-utils", "version": "2.0.0"}`,
				mode: 0o644,
			},
			{
				name: testInstallScript,
				body: "#!/bin/sh\necho installing common-utils\n",
				mode: 0o755,
			},
		}, true) // Gzipped tar also supported

		fakeReg := &fakeRegistry{
			features: map[string]fakeFeatureBlob{
				testFeatureGoRef: {
					digest: testBaseDigest,
					blob:   goTar,
				},
				testFeatureCommonRef: {
					digest: testHitDigest,
					blob:   commonTar,
				},
			},
		}

		prepared, err := Prefetch(
			context.Background(),
			fakeReg,
			[]envspec.DevContainerFeature{
				{
					Ref: testFeatureGoRef,
					With: map[string]envspec.OptionValue{
						testOptVersion: envspec.StringOption("1.24.2"),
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
		assert.Equal(t, map[string]envspec.OptionValue{
			testOptVersion: envspec.StringOption("1.24.2"),
		}, prepared[1].Options)
		assert.Equal(t, testBaseDigest, prepared[1].Digest)
	})
}

type fakeFeatureBlob struct {
	digest string
	blob   []byte
}

type fakeRegistry struct {
	heads     map[string]string
	digests   map[string]string
	features  map[string]fakeFeatureBlob
	headCalls []string
}

func (f *fakeRegistry) Head(_ context.Context, ref string) (string, bool, error) {
	f.headCalls = append(f.headCalls, ref)
	if d, ok := f.heads[ref]; ok {
		return d, true, nil
	}
	return "", false, nil
}

func (f *fakeRegistry) ResolveDigest(_ context.Context, ref string) (string, error) {
	if d, ok := f.digests[ref]; ok {
		return d, nil
	}
	return "sha256:0000000000000000000000000000000000000000000000000000000000000001", nil
}

func (f *fakeRegistry) ImageLabels(context.Context, string) (map[string]string, error) {
	return nil, nil
}

func (f *fakeRegistry) PullFeatureBlob(_ context.Context, ref string) (string, []byte, error) {
	if fb, ok := f.features[ref]; ok {
		return fb.digest, fb.blob, nil
	}
	return "", nil, assert.AnError
}
