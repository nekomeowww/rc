package builder

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/samber/lo"

	"github.com/nekomeowww/rc/enva/pkg/builder/overlays"
	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/builder/toolmanagers/misecli"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/feature"
	"github.com/nekomeowww/rc/enva/pkg/fspath"
	"github.com/nekomeowww/rc/enva/pkg/report"
	"github.com/nekomeowww/rc/enva/pkg/utils"
)

// ApplyResult is what Apply did: every step with its status, the
// overlays it installed, and the activation derived from them.
type ApplyResult struct {
	Steps         []report.BuildStepSummary `json:"steps,omitempty"`
	FailedStep    *report.FailedStep        `json:"failedStep,omitempty"`
	Overlays      []BuiltOverlay            `json:"overlays,omitempty"`
	Activation    Activation                `json:"activation"`
	FailureReason report.ApplyFailureReason `json:"failureReason,omitempty"`
	Error         string                    `json:"error,omitempty"`
	Cancelled     bool                      `json:"cancelled,omitempty"`
}

// Report returns the wire summary of r without its built overlays.
func (r ApplyResult) Report() report.ApplyResult {
	return report.ApplyResult{
		Steps:         r.Steps,
		FailedStep:    r.FailedStep,
		Activation:    r.Activation,
		FailureReason: r.FailureReason,
		Error:         r.Error,
		Cancelled:     r.Cancelled,
	}
}

// Apply replays opts.Spec on the current host, with no capture, in order:
//
//   - system, when its package manager installs packages for opts.OS
//     (every one EnvSpec v1 accepts is a Linux one), else it is skipped;
//   - the userSpace files, under opts.HomeDir and opts.WorkspaceDir;
//   - the userSpace tools, installed with mise from opts.ToolsDir or PATH
//     into opts.ToolDataDir, or mise's default in opts.HomeDir. Later steps
//     run with them activated;
//   - the userSpace setup steps, from opts.HomeDir unless a step names
//     its workdir; a step gated to another OS is skipped. They run before the overlays because a recorded setup
//     step may install an overlay's tool (pixi's own installer);
//   - every overlay built from files, installed into its mount path under
//     opts.Root with its tool from opts.ToolsDir or PATH.
//
// Apply rejects an EnvSpec that sets a field it cannot honor, see
// FindUnsupportedFields, before it runs anything.
//
// Steps run through opts.RunStep, RunHostStep when nil, in opts.StepEnv,
// the environment of the process when nil, with HOME set to opts.HomeDir.
// Apply stops at the first failing step. It needs no root: what the user
// cannot write fails as a step would. The Builder needs a registry client
// only to fetch the Dev Container Features of system. Failures are
// recorded in the returned ApplyResult as well as returned.
//
// opts.Only limits the replay to system or to the rest.
func (b *Builder) Apply(ctx context.Context, opts Options) (*ApplyResult, error) {
	err := opts.Spec.Validate()
	if err != nil {
		return nil, fmt.Errorf("validate envspec: %w", err)
	}

	if fields := FindUnsupportedFields(opts.Spec); len(fields) > 0 {
		return nil, errors.New("envspec sets fields that apply does not support: " + strings.Join(fields, ", "))
	}

	if opts.RunStep == nil {
		opts.RunStep = RunHostStep
	}

	opts = opts.withDefaults()
	if opts.OS != envspec.OS(runtime.GOOS) {
		return nil, fmt.Errorf("cannot apply an environment for %s on %s", opts.OS, runtime.GOOS)
	}

	if opts.HomeDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("find home directory: %w", err)
		}

		opts.HomeDir = home
	}

	if opts.StepEnv == nil {
		opts.StepEnv = os.Environ()
	}

	homeVar := lo.Ternary(opts.OS == envspec.OSWindows, "USERPROFILE", "HOME")

	opts.StepEnv = utils.MergeEnv(opts.StepEnv, map[string]string{
		homeVar: opts.HomeDir,
	})
	if opts.OutputDir == "" {
		dir, err := os.MkdirTemp("", "rc-apply-*")
		if err != nil {
			return nil, fmt.Errorf("create scratch dir: %w", err)
		}
		defer func() {
			_ = os.RemoveAll(dir)
		}()

		opts.OutputDir = dir
	}

	result := &ApplyResult{}

	err = b.apply(ctx, opts, result)
	if err != nil {
		result.Error = err.Error()
		result.Cancelled = ctx.Err() != nil

		return result, err
	}

	return result, nil
}

// apply fills in result: system, the userSpace files and setup steps, and
// the overlays, as Apply lists them.
func (b *Builder) apply(ctx context.Context, opts Options, result *ApplyResult) error {
	progress := report.NewProgress(opts.ProgressWriter)

	if opts.Only.includes(ApplyPartSystem) {
		imageEnv, err := b.applySystem(ctx, opts, progress, result)
		if err != nil {
			return err
		}
		// Later steps and the shell see the containerEnv of the features, as
		// they would in an image built from the EnvSpec.
		opts.StepEnv = utils.MergeEnv(opts.StepEnv, imageEnv)
		addActivationEnv(&result.Activation, imageEnv)
	}

	if !opts.Only.includes(ApplyPartUser) {
		return nil
	}

	if opts.Spec.UserSpace != nil {
		err := writeUserFiles(opts, opts.Spec.UserSpace.Files)
		if err != nil {
			return err
		}

		activation, err := applyTools(ctx, opts, progress, result)
		if err != nil {
			return err
		}

		addActivation(&result.Activation, activation)
		// Setup steps and overlays run with the tools, as a shell of the
		// environment does.
		opts.StepEnv = activate(opts.StepEnv, activation)

		err = applySetup(ctx, opts, progress, opts.Spec.UserSpace.Setup, result)
		if err != nil {
			return err
		}
	}

	return b.applyOverlays(ctx, opts, progress, result)
}

// applySystem runs the steps of the system section when its package
// manager installs packages for opts.OS, and records them, or the skipped
// system section, in result. It returns the containerEnv of the features.
func (b *Builder) applySystem(
	ctx context.Context,
	opts Options,
	progress *report.Progress,
	result *ApplyResult,
) (map[string]string, error) {
	system := opts.Spec.System
	if system == nil || (len(system.Packages) == 0 && len(system.Layers) == 0) {
		return nil, nil
	}

	if osOf := system.PackageManager.OS(); osOf != opts.OS {
		progress.Emit(report.ProgressEvent{
			Phase:   report.PhaseBuildSteps,
			Step:    "system",
			Status:  report.StepStatusSkipped,
			Message: fmt.Sprintf("system installs packages for %s, not %s", osOf, opts.OS),
		})
		result.Steps = append(result.Steps, report.BuildStepSummary{
			Name:   "system",
			Status: report.StepStatusSkipped,
		})

		return nil, nil
	}

	var features []feature.Prepared

	if refs := systemFeatures(opts.Spec); len(refs) > 0 {
		if b.registry == nil {
			return nil, errors.New("fetching dev container features needs a registry client")
		}

		var err error

		features, err = feature.Fetch(ctx, b.registry, refs, filepath.Join(opts.OutputDir, "features"))
		if err != nil {
			return nil, fmt.Errorf("fetch dev container features: %w", err)
		}
	}

	plan, err := NewSystemPlan(opts.Spec, features, opts.Secrets)
	if err != nil {
		return nil, err
	}

	for _, s := range plan.Steps {
		var summary report.BuildStepSummary

		summary, result.FailedStep, err = runStep(ctx, opts, progress, s)
		result.Steps = append(result.Steps, summary)

		if err != nil {
			return nil, err
		}
	}

	return plan.ImageEnv, nil
}

// applyTools installs the userSpace tools with mise, the tool manager
// of auto and the only one FindUnsupportedFields accepts, records the step
// in result, and returns the activation of the tools, nil when there are
// none.
func applyTools(
	ctx context.Context,
	opts Options,
	progress *report.Progress,
	result *ApplyResult,
) (*envspec.ActivationSpec, error) {
	userSpace := opts.Spec.UserSpace
	if len(userSpace.Tools) == 0 {
		return nil, nil
	}

	binary, err := lookUpTool(opts.ToolsDir, misecli.Tool)
	if err != nil {
		return nil, fmt.Errorf("userSpace.tools: %w", err)
	}
	// mise runs in the scratch directory, which a config may name without
	// creating it.
	err = os.MkdirAll(opts.OutputDir, 0o755)
	if err != nil {
		return nil, fmt.Errorf("userSpace.tools: create scratch dir: %w", err)
	}

	in := misecli.Input{
		Tools:      userSpace.Tools,
		Binary:     binary,
		DataDir:    opts.ToolDataDir,
		ScratchDir: opts.OutputDir,
	}

	certEnv := readCABundleEnv(opts)
	s := misecli.InstallStep(in)
	s.Env = lo.Assign(s.Env, certEnv)

	var summary report.BuildStepSummary

	summary, result.FailedStep, err = runStep(ctx, opts, progress, s)
	result.Steps = append(result.Steps, summary)

	if err != nil {
		return nil, err
	}

	return misecli.ReadActivation(ctx, in, utils.MergeEnv(opts.StepEnv, certEnv))
}

// applySetup runs the userSpace setup steps, each with its own variables
// and timeout, and records them in result.
func applySetup(
	ctx context.Context,
	opts Options,
	progress *report.Progress,
	setup []envspec.LifecycleStep,
	result *ApplyResult,
) error {
	for stepItem, lifecycleStep := range setup {
		name := cmp.Or(lifecycleStep.Name, "setup-"+strconv.Itoa(stepItem))
		if lifecycleStep.OS != "" && lifecycleStep.OS != opts.OS {
			progress.Emit(report.ProgressEvent{
				Phase:   report.PhaseBuildSteps,
				Step:    name,
				Status:  report.StepStatusSkipped,
				Message: fmt.Sprintf("step runs on %s, not %s", lifecycleStep.OS, opts.OS),
			})
			result.Steps = append(result.Steps, report.BuildStepSummary{
				Name:   name,
				Status: report.StepStatusSkipped,
			})

			continue
		}

		env, err := resolveStepEnv(lifecycleStep.Env, opts.Secrets)
		if err != nil {
			return fmt.Errorf("userSpace.setup[%d]: %w", stepItem, err)
		}

		dir, err := opts.hostPath(lifecycleStep.Workdir)
		if err != nil {
			return fmt.Errorf("userSpace.setup[%d]: workdir %q: %w", stepItem, lifecycleStep.Workdir, err)
		}

		s := step.Step{
			Name:   name,
			Script: lifecycleStep.Run,
			Dir:    dir,
			Env:    env,
		}
		stepCtx, cancel := ctx, context.CancelFunc(func() {})

		if lifecycleStep.Timeout != "" {
			// Validate checked that the timeout parses.
			timeout, _ := time.ParseDuration(lifecycleStep.Timeout)
			stepCtx, cancel = context.WithTimeout(ctx, timeout)
		}

		var summary report.BuildStepSummary

		summary, result.FailedStep, err = runStep(stepCtx, opts, progress, s)

		cancel()

		result.Steps = append(result.Steps, summary)

		if err != nil {
			return err
		}
	}

	return nil
}

// applyOverlays installs every overlay built from files into its mount
// path under opts.Root and adds its activation to result. Overlays that
// mount an image are skipped.
func (b *Builder) applyOverlays(
	ctx context.Context,
	opts Options,
	progress *report.Progress,
	result *ApplyResult,
) error {
	certEnv := readCABundleEnv(opts)
	for _, overlay := range opts.Spec.Overlays {
		name := "overlay-" + overlay.Name
		if !overlay.Kind.Built() {
			// TODO: pull the image of an oci or weights overlay into its
			// mount path once replay on a host without ImageVolume needs it.
			progress.Emit(report.ProgressEvent{
				Phase:   report.PhaseBuildOverlays,
				Step:    name,
				Status:  report.StepStatusSkipped,
				Message: fmt.Sprintf("overlay kind %s mounts an image", overlay.Kind),
			})
			result.Steps = append(result.Steps, report.BuildStepSummary{
				Name:   name,
				Status: report.StepStatusSkipped,
			})

			continue
		}

		overlayBuilder, ok := b.overlayBuilders.Lookup(overlay.Kind)
		if !ok {
			return fmt.Errorf("overlay %s: kind %q is not supported yet", overlay.Name, overlay.Kind)
		}

		replayer, ok := overlayBuilder.(overlays.Replayer)
		if !ok {
			return fmt.Errorf("overlay %s: kind %q cannot be replayed on a host", overlay.Name, overlay.Kind)
		}

		dir, err := opts.hostPath(overlay.MountPathOrDefault())
		if err != nil {
			return fmt.Errorf("overlay %s: mount path %q: %w", overlay.Name, overlay.MountPathOrDefault(), err)
		}

		err = writeOverlayFiles(dir, overlay, overlayBuilder.Files(overlay))
		if err != nil {
			return err
		}
		// The tool comes from the tools directory where it is mounted,
		// else from PATH, where a recorded setup step installed it.
		toolsDir := resolveOverlayToolsDir(opts.ToolsDir, overlayBuilder)
		in := overlays.ReplayInput{
			Overlay:  overlay,
			Dir:      dir,
			ToolsDir: toolsDir,
			LockMode: opts.LockMode,
		}

		for _, s := range replayer.ReplaySteps(in) {
			s.Env = lo.Assign(s.Env, certEnv)

			var (
				summary report.BuildStepSummary
				err     error
			)

			summary, result.FailedStep, err = runStep(ctx, opts, progress, s)
			result.Steps = append(result.Steps, summary)

			if err != nil {
				return err
			}
		}

		activation, err := replayer.ReadReplayActivation(ctx, in, utils.MergeEnv(opts.StepEnv, certEnv))
		if err != nil {
			return err
		}

		result.Overlays = append(result.Overlays, BuiltOverlay{
			Name:       overlay.Name,
			Activation: activation,
		})
		addActivation(&result.Activation, activation)
	}

	return nil
}

// readCABundleEnv returns SSL_CERT_FILE of opts.CABundleFile when it exists:
// the tools of the tools directory may not trust the host's CA store, and
// on hosts without the tools directory they use the host's own.
func readCABundleEnv(opts Options) map[string]string {
	_, err := os.Stat(opts.CABundleFile)
	if err != nil {
		return nil
	}

	return map[string]string{
		"SSL_CERT_FILE": opts.CABundleFile,
	}
}

// writeUserFiles writes the userSpace files at their host paths, keeping
// a file that exists unless the entry overwrites it.
func writeUserFiles(opts Options, files []envspec.InlineFile) error {
	for _, fileSpec := range files {
		val, err := opts.hostPath(fileSpec.Path)
		if err != nil {
			return fmt.Errorf("write %s: %w", fileSpec.Path, err)
		}

		info, err := os.Lstat(val)
		if err == nil {
			if !fileSpec.Overwrite {
				continue
			}

			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("write %s: target must not be a symbolic link", fileSpec.Path)
			}
		}
		// Validate checked that the mode parses.
		mode, _ := strconv.ParseUint(cmp.Or(fileSpec.Mode, envspec.DefaultInlineFileMode), 8, 32)
		fileMode := fs.FileMode(mode)

		dirMode := fs.FileMode(0o755)
		if fileMode&0o077 == 0 {
			dirMode = 0o700
		}

		err = os.MkdirAll(filepath.Dir(val), dirMode)
		if err != nil {
			return fmt.Errorf("write %s: %w", fileSpec.Path, err)
		}

		// Write atomically via a temp file whose mode is set before writing
		// content, avoiding a world-readable window when tightening an
		// existing file's permissions.
		tmp, err := os.CreateTemp(filepath.Dir(val), ".enva-file-*")
		if err != nil {
			return fmt.Errorf("write %s: %w", fileSpec.Path, err)
		}

		tmpName := tmp.Name()

		err = tmp.Chmod(fileMode)
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)

			return fmt.Errorf("write %s: %w", fileSpec.Path, err)
		}

		_, err = tmp.WriteString(fileSpec.Content)
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)

			return fmt.Errorf("write %s: %w", fileSpec.Path, err)
		}

		err = tmp.Close()
		if err != nil {
			_ = os.Remove(tmpName)

			return fmt.Errorf("write %s: %w", fileSpec.Path, err)
		}

		err = os.Rename(tmpName, val)
		if err != nil {
			_ = os.Remove(tmpName)

			return fmt.Errorf("write %s: %w", fileSpec.Path, err)
		}
	}

	return nil
}

var defaultWorkdirAbs = fspath.MustNewAbs(envspec.DefaultWorkdir)

// hostPath returns where the EnvSpec path p is on the host: ~ and
// relative paths under opts.HomeDir, /workspace under opts.WorkspaceDir,
// and other absolute paths under opts.Root. An empty p is opts.HomeDir.
func (opts Options) hostPath(val string) (string, error) {
	switch {
	case val == "" || val == "~":
		return opts.HomeDir, nil
	case strings.HasPrefix(val, "~/"):
		rel, err := fspath.NewRel(strings.TrimPrefix(val, "~/"))
		if err != nil {
			return "", err
		}

		return rel.Localize(opts.HomeDir)
	case strings.HasPrefix(val, "/"):
		abs, err := fspath.NewAbs(val)
		if err != nil {
			return "", err
		}

		rel, err := defaultWorkdirAbs.Rel(abs)
		if err == nil {
			return rel.Localize(opts.WorkspaceDir)
		}

		return abs.Localize(opts.Root)
	default:
		rel, err := fspath.NewRel(val)
		if err != nil {
			return "", err
		}

		return rel.Localize(opts.HomeDir)
	}
}
