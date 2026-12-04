package misecli

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

// testNode is the tool the tests install.
const testNode = "node"

func TestInstallStep(t *testing.T) {
	t.Parallel()

	scratch := t.TempDir()
	in := Input{
		Tools: map[string]string{
			"python":        "3.12",
			testNode:        "22",
			"npm:@antfu/ni": "0.21.12",
		},
		Binary:     "/opt/rc/env-tools/mise",
		DataDir:    "/opt/rc/envs/py/.tools",
		ScratchDir: scratch,
	}

	s := InstallStep(in)
	assert.Equal(t, "tools", s.Name)
	assert.Equal(t, []string{
		"/opt/rc/env-tools/mise",
		"install",
		"node@22",
		"npm:@antfu/ni@0.21.12",
		"python@3.12",
	}, s.Args)
	assert.Equal(t, scratch, s.Dir)
	assert.Equal(t, map[string]string{
		"MISE_YES":       "1",
		"MISE_DATA_DIR":  "/opt/rc/envs/py/.tools",
		"CARGO_HOME":     "/opt/rc/envs/py/.tools/cargo",
		"RUSTUP_HOME":    "/opt/rc/envs/py/.tools/rustup",
		"MISE_CACHE_DIR": filepath.Join(scratch, "cache", "mise"),
	}, s.Env)

	t.Run("keeps mise's default data directory", func(t *testing.T) {
		t.Parallel()

		s := InstallStep(Input{
			Tools: map[string]string{
				testNode: "22",
			},
			Binary: "mise",
		})
		assert.Equal(t, map[string]string{
			"MISE_YES": "1",
		}, s.Env)
		assert.NotEmpty(t, s.Dir)
	})
}

func TestDataDirEnv(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		dir        string
		wantCargo  string
		wantRustup string
	}{
		{
			name:       "preserves POSIX container paths on every host OS",
			dir:        "/opt/rc/envs/rust/.tools",
			wantCargo:  "/opt/rc/envs/rust/.tools/cargo",
			wantRustup: "/opt/rc/envs/rust/.tools/rustup",
		},
		{
			name:       "preserves Windows paths on every host OS",
			dir:        `C:\rc\envs\rust\.tools`,
			wantCargo:  `C:\rc\envs\rust\.tools\cargo`,
			wantRustup: `C:\rc\envs\rust\.tools\rustup`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, map[string]string{
				"MISE_DATA_DIR": tc.dir,
				"CARGO_HOME":    tc.wantCargo,
				"RUSTUP_HOME":   tc.wantRustup,
			}, DataDirEnv(tc.dir))
		})
	}

	t.Run("returns nil for empty dir", func(t *testing.T) {
		t.Parallel()

		assert.Nil(t, DataDirEnv(""))
	})
}
