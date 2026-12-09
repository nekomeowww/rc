package pixi

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/samber/lo"

	"github.com/nekomeowww/rc/enva/pkg/builder/overlays"
	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/utils"
)

var _ overlays.Replayer = Builder{}

// ReplaySteps returns the step that runs pixi install in the overlay's
// directory on the host, with its lockfile as InstallStep does, and with
// pixi's own caches of the host user.
func (Builder) ReplaySteps(in overlays.ReplayInput) []step.Step {
	args := []string{
		filepath.Join(in.ToolsDir, tool),
		"install",
	}
	if lock := lockFlag(in.Overlay, in.LockMode); lock != "" {
		args = append(args, lock)
	}

	args = append(args,
		"-e",
		cmp.Or(in.Overlay.EnvName, defaultEnvName),
		"--manifest-path",
		filepath.Join(in.Dir, envspec.PixiManifestFile),
	)

	return []step.Step{
		{
			Name: "overlay-" + in.Overlay.Name,
			Args: args,
			Dir:  in.Dir,
		},
	}
}

// ReadReplayActivation runs `pixi shell-hook --json` with env and turns
// its variables into the activation: PATH into the entries pixi put before
// env's PATH, which on Windows are not only the environment's bin, and
// every other variable except those in buildOnlyEnv.
func (Builder) ReadReplayActivation(
	ctx context.Context,
	in overlays.ReplayInput,
	env []string,
) (*envspec.ActivationSpec, error) {
	cmd := exec.CommandContext(ctx,
		filepath.Join(in.ToolsDir, tool),
		"shell-hook",
		"--json",
		"-e",
		cmp.Or(in.Overlay.EnvName, defaultEnvName),
		"--manifest-path",
		filepath.Join(in.Dir, envspec.PixiManifestFile),
	)
	cmd.Dir = in.Dir
	cmd.Env = env

	raw, err := cmd.Output()
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return nil, fmt.Errorf("overlay %s: pixi shell-hook: %w: %s", in.Overlay.Name, err, exitErr.Stderr)
	}

	if err != nil {
		return nil, fmt.Errorf("overlay %s: pixi shell-hook: %w", in.Overlay.Name, err)
	}

	hook, err := decodeShellHook(in.Overlay.Name, raw)
	if err != nil {
		return nil, err
	}

	// Windows names the variable Path; environment names are
	// case-insensitive there.
	isBuildOnly := func(key string, _ string) bool {
		return slices.ContainsFunc(buildOnlyEnv, func(name string) bool {
			return strings.EqualFold(key, name)
		})
	}
	hookPath, _ := lo.FindKeyBy(hook, func(key string, _ string) bool {
		return strings.EqualFold(key, "PATH")
	})
	_, envPath, _ := utils.LookupEnv(env, "PATH")

	return &envspec.ActivationSpec{
		PathPrepend: lo.Without(filepath.SplitList(hook[hookPath]), filepath.SplitList(envPath)...),
		Env:         lo.OmitBy(hook, isBuildOnly),
	}, nil
}
