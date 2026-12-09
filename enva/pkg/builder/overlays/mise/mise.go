// Package mise builds mise overlays: it installs the tools of an
// overlay's mise.toml and .tool-versions into its mount path, which
// becomes the overlay's mise data directory, and turns the project's
// `mise env --json` output into its activation.
package mise

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"al.essio.dev/pkg/shellescape"
	"github.com/samber/lo"

	"github.com/nekomeowww/rc/enva/pkg/builder/overlays"
	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/builder/toolmanagers/misecli"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

// Builder builds mise overlays.
type Builder struct{}

var _ overlays.Builder = Builder{}

// Kind returns envspec.OverlayKindMise.
func (Builder) Kind() envspec.OverlayKind {
	return envspec.OverlayKindMise
}

// Tools returns the mise binary.
func (Builder) Tools() []string {
	return []string{
		misecli.Tool,
	}
}

// Files returns the overlay's files.
func (Builder) Files(ov envspec.OverlayRef) map[string]string {
	return ov.Files
}

// InstallStep returns the step that runs `mise install` of the overlay's
// config files in its mount path, and writes the project's
// `mise env --json` output and the PATH it ran with to the scratch
// directory for ReadActivation.
func (Builder) InstallStep(in overlays.Input) step.Step {
	install := misecli.InstallStep(miseInput(in, filepath.Join(in.ToolsDir, misecli.Tool)))
	binary := shellescape.Quote(install.Args[0])

	return step.Step{
		Name: "overlay-" + in.Overlay.Name,
		Script: fmt.Sprintf(
			"cd %s\n%s\numask 077\n%s env --json > %s\nprintf '%%s' \"$PATH\" > %s",
			shellescape.Quote(in.MountPath),
			strings.Join(lo.Map(install.Args, func(arg string, _ int) string { return shellescape.Quote(arg) }), " "),
			binary,
			shellescape.Quote(activationFile(in)),
			shellescape.Quote(activationFile(in)+".path"),
		),
		Env: install.Env,
	}
}

// ReadActivation puts the installed tools' directories on PATH and sets
// the variables `mise env` reported.
func (Builder) ReadActivation(in overlays.Input) (*envspec.ActivationSpec, error) {
	raw, err := os.ReadFile(activationFile(in))
	if err != nil {
		return nil, fmt.Errorf("overlay %s: read mise env output: %w", in.Overlay.Name, err)
	}

	basePath, err := os.ReadFile(activationFile(in) + ".path")
	if err != nil {
		return nil, fmt.Errorf("overlay %s: read the PATH of mise env: %w", in.Overlay.Name, err)
	}

	activation, err := misecli.DecodeActivation(raw, string(basePath))
	if err != nil {
		return nil, fmt.Errorf("overlay %s: %w", in.Overlay.Name, err)
	}

	return activation, nil
}

// miseInput returns how mise installs the overlay with binary: the config
// files of its mount path only, into the mount path.
func miseInput(in overlays.Input, binary string) misecli.Input {
	return misecli.Input{
		Binary:     binary,
		ConfigDir:  in.MountPath,
		DataDir:    in.MountPath,
		ScratchDir: in.ScratchDir,
	}
}

// activationFile is where InstallStep writes the mise env output.
func activationFile(in overlays.Input) string {
	return filepath.Join(in.ScratchDir, "activation-"+in.Overlay.Name+".json")
}
