package mise

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/builder/overlays"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

const (
	testMountPath = "/opt/rc/envs/web/tools"
	testToolsDir  = "/opt/rc/env-tools"
)

func testInput(scratch string) overlays.Input {
	return overlays.Input{
		Overlay: envspec.OverlayRef{
			Name: "tools",
			Kind: envspec.OverlayKindMise,
			Files: map[string]string{
				envspec.MiseConfigFile: "[tools]\nnode = \"22\"\n",
			},
		},
		MountPath:  testMountPath,
		ToolsDir:   testToolsDir,
		ScratchDir: scratch,
	}
}

func TestBuilder(t *testing.T) {
	t.Parallel()

	scratch := t.TempDir()
	in := testInput(scratch)
	wantEnv := map[string]string{
		"MISE_YES":                  "1",
		"MISE_DATA_DIR":             testMountPath,
		"CARGO_HOME":                testMountPath + "/cargo",
		"RUSTUP_HOME":               testMountPath + "/rustup",
		"MISE_CACHE_DIR":            filepath.Join(scratch, "cache", "mise"),
		"MISE_TRUSTED_CONFIG_PATHS": testMountPath,
		"MISE_CEILING_PATHS":        filepath.Dir(testMountPath),
		"MISE_GLOBAL_CONFIG_FILE":   filepath.Join(testMountPath, ".rc-no-global-mise.toml"),
	}

	assert.Equal(t, envspec.OverlayKindMise, Builder{}.Kind())
	assert.Equal(t, []string{"mise"}, Builder{}.Tools())
	assert.Equal(t, in.Overlay.Files, Builder{}.Files(in.Overlay))

	t.Run("installs the config files of the mount path into it", func(t *testing.T) {
		t.Parallel()

		s := Builder{}.InstallStep(in)
		assert.Equal(t, "overlay-tools", s.Name)
		assert.Equal(t, wantEnv, s.Env)

		activation := filepath.Join(scratch, "activation-tools.json")
		assert.Equal(t, "cd "+testMountPath+"\n"+
			filepath.Join(testToolsDir, "mise")+" install\n"+
			"umask 077\n"+
			filepath.Join(testToolsDir, "mise")+" env --json > "+activation+"\n"+
			"printf '%s' \"$PATH\" > "+activation+".path", s.Script)
	})

	t.Run("replays with the tool from the tools dir or PATH", func(t *testing.T) {
		t.Parallel()

		replayIn := overlays.ReplayInput{
			Overlay:  in.Overlay,
			Dir:      testMountPath,
			ToolsDir: testToolsDir,
		}
		wantReplayEnv := map[string]string{
			"MISE_YES":                  "1",
			"MISE_DATA_DIR":             testMountPath,
			"CARGO_HOME":                testMountPath + "/cargo",
			"RUSTUP_HOME":               testMountPath + "/rustup",
			"MISE_TRUSTED_CONFIG_PATHS": testMountPath,
			"MISE_CEILING_PATHS":        filepath.Dir(testMountPath),
			"MISE_GLOBAL_CONFIG_FILE":   filepath.Join(testMountPath, ".rc-no-global-mise.toml"),
		}
		steps := Builder{}.ReplaySteps(replayIn)
		require.Len(t, steps, 1)
		assert.Equal(t, "overlay-tools", steps[0].Name)
		assert.Equal(t, []string{filepath.Join(testToolsDir, "mise"), "install"}, steps[0].Args)
		assert.Equal(t, testMountPath, steps[0].Dir)
		assert.Equal(t, wantReplayEnv, steps[0].Env)

		onPath := replayIn
		onPath.ToolsDir = ""
		assert.Equal(t, []string{"mise", "install"}, Builder{}.ReplaySteps(onPath)[0].Args)
	})

	t.Run("reads the activation the install step wrote", func(t *testing.T) {
		t.Parallel()

		scratch := t.TempDir()
		in := testInput(scratch)
		bin := testMountPath + "/installs/node/22/bin"
		require.NoError(t, os.WriteFile(filepath.Join(scratch, "activation-tools.json"),
			[]byte(`{"PATH":"`+bin+`:/usr/bin:/bin","NODE_ENV":"production"}`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(scratch, "activation-tools.json.path"), []byte("/usr/bin:/bin"), 0o644))

		activation, err := Builder{}.ReadActivation(in)
		require.NoError(t, err)
		assert.Equal(t, &envspec.ActivationSpec{
			PathPrepend: []string{
				bin,
			},
			Env: map[string]string{
				"NODE_ENV": "production",
			},
		}, activation)

		_, err = Builder{}.ReadActivation(testInput(t.TempDir()))
		require.ErrorContains(t, err, "overlay tools: read mise env output")
	})
}
