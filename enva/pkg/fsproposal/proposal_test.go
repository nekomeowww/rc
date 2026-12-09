package fsproposal

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

const (
	testHome         = "/home/user"
	testPrefix       = "/opt/rc/envs/py"
	testPixiManifest = "[workspace]\nname = \"py\"\nchannels = [\"conda-forge\"]\nplatforms = [\"linux-64\"]\n\n" +
		"[dependencies]\npython = \"3.12.*\"\n"
	testPixiLock   = "version: 6\n"
	testMiseConfig = "[tools]\nnode = \"22\"\n"
)

func baseSpec() *envspec.EnvSpec {
	return &envspec.EnvSpec{
		SchemaVersion: envspec.SchemaVersionV1,
		Platform: envspec.PlatformSpec{
			OS:   envspec.OSLinux,
			Arch: envspec.ArchAMD64,
		},
		Base: envspec.BaseSpec{
			Preset: envspec.DefaultBasePreset,
		},
	}
}

func created(p string) Change {
	return Change{Path: p, Kind: ChangeKindCreate}
}

func modified(p string) Change {
	return Change{Path: p, Kind: ChangeKindModify}
}

// summarize renders entries the way a review lists them.
func summarize(entries []Entry) []string {
	out := make([]string, 0, len(entries))

	for _, e := range entries {
		mark := "x"
		if e.Kept() {
			mark = "+"
		}

		line := mark + " " + e.Reason.String() + " " + e.Path
		if e.Declaration != "" {
			line += " (" + e.Declaration + ")"
		}

		out = append(out, line)
	}

	return out
}

// TestComputeProposalHome is the agreed example: a Home environment where
// the session edited dotfiles, pinned node with mise, and set up a pixi
// project, which only a Prefix environment can declare.
func TestComputeProposalHome(t *testing.T) {
	t.Parallel()

	files := fstest.MapFS{
		"home/user/.bashrc":                            {Data: []byte("export HF_HOME=$HOME/.cache/hf\n"), Mode: 0o644},
		"home/user/.config/mise.toml":                  {Data: []byte(testMiseConfig), Mode: 0o644},
		"home/user/proj/pixi.toml":                     {Data: []byte(testPixiManifest), Mode: 0o644},
		"home/user/proj/pixi.lock":                     {Data: []byte(testPixiLock), Mode: 0o644},
		"home/user/proj/.pixi/envs/default/bin/python": {Data: []byte("\x7fELF\x00"), Mode: 0o755},
		"home/user/data/model.txt":                     {Data: []byte(strings.Repeat("a", MaxFileBytes+1)), Mode: 0o644},
	}
	changes := []Change{
		modified(testHome + "/.bashrc"),
		created(testHome + "/.config/mise.toml"),
		created(testHome + "/proj/pixi.toml"),
		created(testHome + "/proj/pixi.lock"),
		created(testHome + "/proj/.pixi/envs/default/bin/python"),
		created(testHome + "/data/model.txt"),
		{Path: testHome + "/old.txt", Kind: ChangeKindDelete},
	}
	current := baseSpec()

	proposal, err := ComputeProposal(context.Background(), current, changes, files, WithHome(testHome))

	require.NoError(t, err)
	assert.Equal(t, []string{
		"+ file ~/.bashrc",
		"+ file ~/.config/mise.toml (tool node 22)",
		"x large-file ~/data/model.txt",
		"x deleted ~/old.txt",
		"x binary-file ~/proj/.pixi/envs/default/bin/python",
		"+ file ~/proj/pixi.lock",
		"+ file ~/proj/pixi.toml",
	}, summarize(proposal.Entries))
	assert.Equal(t, []string{
		"the pixi project in /home/user/proj needs a Prefix environment, which keeps overlays; " +
			"its files are proposed as files",
	}, proposal.Warnings)
	require.NotNil(t, proposal.Spec.UserSpace)
	assert.Equal(t, envspec.ToolManager("mise"), proposal.Spec.UserSpace.ToolManager)
	assert.Equal(t, map[string]string{"node": "22"}, proposal.Spec.UserSpace.Tools)
	assert.Empty(t, proposal.Spec.Overlays, "only a Prefix environment keeps overlays")
	assert.Len(t, proposal.Spec.UserSpace.Files, 4)
	assert.Nil(t, current.UserSpace, "the current spec must not change")
}

// TestComputeProposalPrefix declares a pixi overlay from the manifest the
// session wrote into the prefix, and counts what pixi installed there as
// rebuilt by it.
func TestComputeProposalPrefix(t *testing.T) {
	t.Parallel()

	files := fstest.MapFS{
		"opt/rc/envs/py/pixi.toml":                     {Data: []byte(testPixiManifest), Mode: 0o644},
		"opt/rc/envs/py/pixi.lock":                     {Data: []byte(testPixiLock), Mode: 0o644},
		"opt/rc/envs/py/.pixi/envs/default/bin/python": {Data: []byte("\x7fELF\x00"), Mode: 0o755},
		"opt/rc/envs/py/notes/todo.txt":                {Data: []byte("x\n"), Mode: 0o644},
	}
	changes := []Change{
		created(testPrefix + "/pixi.toml"),
		created(testPrefix + "/pixi.lock"),
		created(testPrefix + "/.pixi/envs/default/bin/python"),
		created(testPrefix + "/notes/todo.txt"),
	}

	proposal, err := ComputeProposal(context.Background(), baseSpec(), changes, files,
		WithHome("/tmp/scratch"),
		WithPrefix(testPrefix),
	)

	require.NoError(t, err)
	assert.Equal(t, []string{
		"+ rebuilt /opt/rc/envs/py/.pixi/envs/default/bin/python (pixi overlay py)",
		"x unsupported-path /opt/rc/envs/py/notes/todo.txt",
		"+ declared /opt/rc/envs/py/pixi.lock (pixi overlay py)",
		"+ declared /opt/rc/envs/py/pixi.toml (pixi overlay py)",
	}, summarize(proposal.Entries))
	require.Len(t, proposal.Spec.Overlays, 1)
	assert.Equal(t, envspec.OverlayRef{
		Name:      "py",
		Kind:      envspec.OverlayKindPixi,
		LockPath:  "pixi.lock",
		MountPath: testPrefix,
		Files: map[string]string{
			"pixi.toml": testPixiManifest,
			"pixi.lock": testPixiLock,
		},
	}, proposal.Spec.Overlays[0])
	assert.Equal(t, []Declaration{
		{
			Group:  "overlay",
			Name:   "py",
			Kind:   "pixi",
			Dir:    testPrefix,
			Source: "pixi.toml",
		},
	}, proposal.Declarations)
	assert.Empty(t, proposal.Warnings)
}

func TestComputeProposalDeclaresOnlyChangedManifests(t *testing.T) {
	t.Parallel()

	files := fstest.MapFS{
		"home/user/proj/mise.toml": {Data: []byte(testMiseConfig), Mode: 0o644},
		"home/user/proj/README.md": {Data: []byte("# proj\n"), Mode: 0o644},
	}

	changes := []Change{modified(testHome + "/proj/README.md")}

	proposal, err := ComputeProposal(context.Background(), baseSpec(), changes, files, WithHome(testHome))

	require.NoError(t, err)
	assert.Equal(t, []string{"+ file ~/proj/README.md"}, summarize(proposal.Entries))
	assert.Empty(t, proposal.Declarations, "an unchanged mise.toml declares nothing")
	assert.Empty(t, proposal.Spec.UserSpace.Tools)
}

func TestComputeProposalRejects(t *testing.T) {
	t.Parallel()

	_, err := ComputeProposal(context.Background(), nil, nil, fstest.MapFS{})
	require.ErrorContains(t, err, "current envspec is nil")

	relative := []Change{{Path: "relative", Kind: ChangeKindCreate}}
	_, err = ComputeProposal(context.Background(), baseSpec(), relative, fstest.MapFS{})
	require.ErrorContains(t, err, "must be absolute")
}
