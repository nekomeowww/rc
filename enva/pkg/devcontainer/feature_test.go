package devcontainer_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/devcontainer"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

func TestParseFeatureMetadata(t *testing.T) {
	t.Parallel()

	t.Run("parses JSONC", func(t *testing.T) {
		t.Parallel()

		meta, err := devcontainer.ParseFeatureMetadata([]byte(`{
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
			"dependsOn": {
				"ghcr.io/devcontainers/features/git:1": {},
			},
		}`))
		require.NoError(t, err)
		assert.Equal(t, "go", meta.ID)
		assert.Equal(t, "/usr/local/go", meta.ContainerEnv["GOROOT"])
		assert.Equal(t, []string{"ghcr.io/devcontainers/features/common-utils"}, meta.InstallsAfter)
		assert.Equal(t, "true", string(meta.Options["installGoTools"].Default))
		require.NoError(t, meta.CheckAllowed())
	})

	tests := []struct {
		name    string
		input   string
		wantErr string
	}{
		{
			name:    "rejects an empty document",
			input:   "",
			wantErr: "is empty",
		},
		{
			name:    "rejects a document without an id",
			input:   `{"version": "1.0.0"}`,
			wantErr: `missing required field "id"`,
		},
		{
			name:    "rejects a numeric option default, which the specification does not allow",
			input:   `{"id": "go", "options": {"jobs": {"type": "string", "default": 4}}}`,
			wantErr: "parse devcontainer-feature.json",
		},
		{
			name:    "rejects dependsOn given as an array",
			input:   `{"id": "go", "dependsOn": ["ghcr.io/devcontainers/features/git:1"]}`,
			wantErr: "dependsOn must be an object",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := devcontainer.ParseFeatureMetadata([]byte(tc.input))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestFeatureMetadataCheckAllowed(t *testing.T) {
	t.Parallel()

	privTrue := true
	privFalse := false

	tests := []struct {
		name       string
		meta       *devcontainer.FeatureMetadata
		wantSubstr string
	}{
		{
			name: "accepts a safe feature",
			meta: &devcontainer.FeatureMetadata{
				ID:         "go",
				Privileged: &privFalse,
			},
		},
		{
			name: "rejects privileged",
			meta: &devcontainer.FeatureMetadata{
				ID:         "dind",
				Privileged: &privTrue,
			},
			wantSubstr: "privileged",
		},
		{
			name: "rejects capAdd",
			meta: &devcontainer.FeatureMetadata{
				ID:     "debugger",
				CapAdd: []string{"SYS_PTRACE"},
			},
			wantSubstr: "capAdd",
		},
		{
			name: "rejects securityOpt",
			meta: &devcontainer.FeatureMetadata{
				ID:          "sec",
				SecurityOpt: []string{"seccomp=unconfined"},
			},
			wantSubstr: "securityOpt",
		},
		{
			name: "rejects mounts",
			meta: mustParseFeatureMetadata(t, `{
				"id": "docker-outside",
				"mounts": ["source=/var/run/docker.sock,target=/var/run/docker.sock,type=bind"]
			}`),
			wantSubstr: "mounts",
		},
		{
			name: "rejects entrypoint",
			meta: &devcontainer.FeatureMetadata{
				ID:         "sshd",
				Entrypoint: "/usr/local/share/ssh-init.sh",
			},
			wantSubstr: "entrypoint",
		},
		{
			name:       "rejects nil metadata",
			wantSubstr: "nil",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := tc.meta.CheckAllowed()
			if tc.wantSubstr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantSubstr)
		})
	}
}

func mustParseFeatureMetadata(t *testing.T, raw string) *devcontainer.FeatureMetadata {
	t.Helper()

	meta, err := devcontainer.ParseFeatureMetadata([]byte(raw))
	require.NoError(t, err)

	return meta
}

func TestFeatureOptionEnv(t *testing.T) {
	t.Parallel()

	t.Run("maps defaults and options to environment variables", func(t *testing.T) {
		t.Parallel()

		f := devcontainer.Feature{
			Ref: testGoFeatureRef,
			Options: map[string]envspec.OptionValue{
				testOptionVersion: envspec.StringOption("1.24.2"),
				"installGoTools":  envspec.BoolOption(false),
				"threads":         envspec.Int64Option(4),
				"---":             envspec.StringOption("dropped"),
			},
			Metadata: mustParseFeatureMetadata(t, `{
				"id": "go",
				"options": {
					"version": {"type": "string", "default": "1.23"},
					"installGoTools": {"type": "boolean", "default": true},
					"max-retries": {"type": "string", "default": "3"},
					"noDefault": {"type": "string"},
				},
			}`),
		}

		assert.Equal(t, map[string]string{
			"VERSION":        "1.24.2",
			"INSTALLGOTOOLS": "false",
			"MAX_RETRIES":    "3",
			"THREADS":        "4",
		}, f.OptionEnv())
	})

	t.Run("uses only the options before the feature is fetched", func(t *testing.T) {
		t.Parallel()

		f := devcontainer.Feature{
			Ref: testGoFeatureRef,
			Options: map[string]envspec.OptionValue{
				testOptionVersion: envspec.StringOption("1.24.2"),
			},
		}
		assert.Equal(t, map[string]string{
			"VERSION": "1.24.2",
		}, f.OptionEnv())
	})
}

func TestNormalizeOptionName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		option string
		want   string
	}{
		{
			name:   "upper-cases a plain name",
			option: "installGoTools",
			want:   "INSTALLGOTOOLS",
		},
		{
			name:   "replaces characters outside identifiers with underscores",
			option: "max-retries.count",
			want:   "MAX_RETRIES_COUNT",
		},
		{
			name:   "drops leading digits and underscores",
			option: "_2fa",
			want:   "FA",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, devcontainer.NormalizeOptionName(tc.option))
		})
	}
}

func TestFeatureReferences(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		feature  devcontainer.Feature
		wantRepo string
		wantID   string
		wantDeps []string
	}{
		{
			name: "strips the tag and lists installsAfter before sorted dependsOn",
			feature: devcontainer.Feature{
				Ref: testGoFeatureRef,
				Metadata: &devcontainer.FeatureMetadata{
					ID: "go",
					InstallsAfter: []string{
						testCommonRepo,
					},
					DependsOn: map[string]any{
						testNodeFeature:                       map[string]any{},
						"registry.example.com/features/git:1": map[string]any{},
					},
				},
			},
			wantRepo: "registry.example.com/features/go",
			wantID:   "go",
			wantDeps: []string{
				testCommonRepo,
				"registry.example.com/features/git:1",
				testNodeFeature,
			},
		},
		{
			name: "strips a digest",
			feature: devcontainer.Feature{
				Ref: "registry.example.com/features/go@sha256:2222222222222222222222222222222222222222222222222222222222222222",
			},
			wantRepo: "registry.example.com/features/go",
		},
		{
			name: "keeps a reference it cannot parse",
			feature: devcontainer.Feature{
				Ref: "Not A Ref",
			},
			wantRepo: "Not A Ref",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.wantRepo, tc.feature.Repository())
			assert.Equal(t, tc.wantID, tc.feature.ID())
			assert.Equal(t, tc.wantDeps, tc.feature.Dependencies())
		})
	}
}

func TestFeatureEnvSpec(t *testing.T) {
	t.Parallel()

	t.Run("round-trips through an EnvSpec feature reference", func(t *testing.T) {
		t.Parallel()

		ref := envspec.DevContainerFeature{
			Ref: testGoFeatureRef,
			With: map[string]envspec.OptionValue{
				testOptionVersion: envspec.StringOption("1.26"),
			},
		}
		f := devcontainer.FeatureFromEnvSpec(ref)
		assert.Nil(t, f.Metadata)
		assert.Equal(t, ref, f.EnvSpec())
	})
}

func TestFeatureInstallStep(t *testing.T) {
	t.Parallel()

	t.Run("runs install.sh with the users and options", func(t *testing.T) {
		t.Parallel()

		f := devcontainer.Feature{
			Ref: "ghcr.io/devcontainers/features/go:1",
			Options: map[string]envspec.OptionValue{
				"goVersion": envspec.StringOption("1.24"),
			},
			Metadata: &devcontainer.FeatureMetadata{
				ID: "go",
			},
		}

		s := f.InstallStep("/tmp/features/a b", devcontainer.DefaultInstallUsers)

		assert.Equal(t, "install-feature-go", s.Name)
		assert.Equal(t, "cd '/tmp/features/a b' && chmod +x ./install.sh && ./install.sh", s.Script)
		assert.Equal(t, map[string]string{
			"_REMOTE_USER":         envspec.RuntimeUser,
			"_REMOTE_USER_HOME":    envspec.RuntimeUserHome,
			"_CONTAINER_USER":      envspec.RuntimeUser,
			"_CONTAINER_USER_HOME": envspec.RuntimeUserHome,
			"GOVERSION":            "1.24",
		}, s.Env)
	})
}
