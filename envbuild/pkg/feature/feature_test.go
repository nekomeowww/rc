package feature

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

const (
	testBaseDigest        = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	testHitDigest         = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	testFeatureGoRef      = "registry.example.com/features/go:1"
	testFeatureCommonRef  = "registry.example.com/features/common-utils:2"
	testOptVersion        = "version"
	testOptInstallGoTools = "installGoTools"
	testInstallScript     = "install.sh"
)

func TestParseMetadata(t *testing.T) {
	t.Run("parses JSONC", func(t *testing.T) {
		raw := []byte(`{
			// Comment allowed in JSONC
			"id": "go",
			"version": "1.2.3",
			"options": {
				"version": {
					"type": "string",
					"default": "latest",
				},
				"installGoTools": {
					"type": "boolean",
					"default": true,
				},
			},
			"containerEnv": {
				"GOROOT": "/usr/local/go",
			},
			"installsAfter": [
				"ghcr.io/devcontainers/features/common-utils",
			],
		}`)

		meta, err := ParseMetadata(raw)
		require.NoError(t, err)
		assert.Equal(t, "go", meta.ID)
		assert.Equal(t, "/usr/local/go", meta.ContainerEnv["GOROOT"])
		assert.Equal(t, []string{"ghcr.io/devcontainers/features/common-utils"}, meta.InstallsAfter)
		require.NoError(t, CheckAllowed(meta))
	})
}

func TestCheckAllowed(t *testing.T) {
	privTrue := true
	privFalse := false

	tests := []struct {
		name       string
		meta       *Metadata
		wantErr    bool
		wantSubstr string
	}{
		{
			name: "accepts a safe feature",
			meta: &Metadata{
				ID:         "go",
				Privileged: &privFalse,
			},
			wantErr: false,
		},
		{
			name: "rejects privileged",
			meta: &Metadata{
				ID:         "dind",
				Privileged: &privTrue,
			},
			wantErr:    true,
			wantSubstr: "privileged",
		},
		{
			name: "rejects capAdd",
			meta: &Metadata{
				ID:     "debugger",
				CapAdd: []string{"SYS_PTRACE"},
			},
			wantErr:    true,
			wantSubstr: "capAdd",
		},
		{
			name: "rejects securityOpt",
			meta: &Metadata{
				ID:          "sec",
				SecurityOpt: []string{"seccomp=unconfined"},
			},
			wantErr:    true,
			wantSubstr: "securityOpt",
		},
		{
			name: "rejects mounts",
			meta: &Metadata{
				ID:     "docker-outside",
				Mounts: []any{"source=/var/run/docker.sock,target=/var/run/docker.sock,type=bind"},
			},
			wantErr:    true,
			wantSubstr: "mounts",
		},
		{
			name: "rejects entrypoint",
			meta: &Metadata{
				ID:         "sshd",
				Entrypoint: "/usr/local/share/ssh-init.sh",
			},
			wantErr:    true,
			wantSubstr: "entrypoint",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckAllowed(tc.meta)
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantSubstr)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestSort(t *testing.T) {
	t.Run("orders features topologically", func(t *testing.T) {
		input := []Prepared{
			{
				Ref: "registry.example.com/features/app:1",
				Metadata: Metadata{
					ID: "app",
					DependsOn: map[string]any{
						testFeatureGoRef: map[string]any{},
					},
				},
			},
			{
				Ref: testFeatureGoRef,
				Metadata: Metadata{
					ID: "go",
					InstallsAfter: []string{
						"registry.example.com/features/common-utils",
					},
				},
			},
			{
				Ref: testFeatureCommonRef,
				Metadata: Metadata{
					ID: "common-utils",
				},
			},
		}

		sorted, err := Sort(input)
		require.NoError(t, err)
		require.Len(t, sorted, 3)
		assert.Equal(t, "common-utils", sorted[0].Metadata.ID)
		assert.Equal(t, "go", sorted[1].Metadata.ID)
		assert.Equal(t, "app", sorted[2].Metadata.ID)
	})

	t.Run("detects cycles", func(t *testing.T) {
		input := []Prepared{
			{
				Ref: "registry.example.com/features/a:1",
				Metadata: Metadata{
					ID:            "a",
					InstallsAfter: []string{"registry.example.com/features/b:1"},
				},
			},
			{
				Ref: "registry.example.com/features/b:1",
				Metadata: Metadata{
					ID:            "b",
					InstallsAfter: []string{"registry.example.com/features/a:1"},
				},
			},
		}

		_, err := Sort(input)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cyclic")
	})
}

func TestOptionEnv(t *testing.T) {
	t.Run("maps options and defaults to env names", func(t *testing.T) {
		meta := Metadata{
			ID: "go",
			Options: map[string]OptionDef{
				testOptVersion: {
					Type:    "string",
					Default: "1.23",
				},
				testOptInstallGoTools: {
					Type:    "boolean",
					Default: true,
				},
				"max-retries": {
					Type:    "string",
					Default: "3",
				},
			},
		}

		env := OptionEnv(meta, map[string]envspec.OptionValue{
			testOptVersion:        envspec.StringOption("1.24.2"),
			testOptInstallGoTools: envspec.BoolOption(false),
			"threads":             envspec.Int64Option(4),
		})

		assert.Equal(t, "1.24.2", env["VERSION"])
		assert.Equal(t, "false", env["INSTALLGOTOOLS"])
		assert.Equal(t, "3", env["MAX_RETRIES"])
		assert.Equal(t, "4", env["THREADS"])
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
				name: featureMetadataFilename,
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
				name: featureMetadataFilename,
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
