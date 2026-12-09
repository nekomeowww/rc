package builder

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"

	"github.com/nekomeowww/rc/enva/pkg/builder/overlays"
	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/feature"
	"github.com/nekomeowww/rc/enva/pkg/fslayer"
	"github.com/nekomeowww/rc/enva/pkg/registry"
	"github.com/nekomeowww/rc/enva/pkg/report"
)

// StepRunner runs one step with the full environment env, writing its output
// to out.
type StepRunner func(ctx context.Context, s step.Step, env []string, out io.Writer) error

// RegistryClient abstracts OCI registry operations needed by enva so
// production code uses go-containerregistry while unit tests can inject fakes.
type RegistryClient interface {
	// Head checks whether ref exists in the registry and returns its manifest
	// digest (sha256:...) and found=true on hit, or ("", false, nil) on 404.
	Head(ctx context.Context, ref string) (digest string, found bool, err error)

	// ResolveDigest resolves an OCI image reference (tag or digest) to its
	// canonical manifest digest (sha256:...).
	ResolveDigest(ctx context.Context, ref string) (string, error)

	// PullLayer returns the layer of mediaType of the OCI artifact at ref,
	// such as a Dev Container Feature (ghcr.io/devcontainers/features/go:1).
	PullLayer(ctx context.Context, ref string, mediaType types.MediaType) (v1.Layer, error)
	// FetchImageLabels returns the labels in the config of the image at ref.
	FetchImageLabels(ctx context.Context, ref string) (map[string]string, error)
}

// ImagePusher appends a layer to a base image and pushes the result.
type ImagePusher interface {
	AppendAndPush(ctx context.Context, req registry.PushRequest) (digest string, err error)
}

// Options configures the stages of an in-place build. Each stage fills in
// the defaults of the fields it reads (see withDefaults) before it starts.
type Options struct {
	Spec *envspec.EnvSpec
	// OS is the OS the steps run on. Apply skips the parts of Spec gated
	// to another OS and refuses to run on another host. Defaults to the
	// OS of the current process.
	OS envspec.OS
	// LockMode controls how overlay lockfiles resolve.
	LockMode       envspec.LockMode
	RegistryPrefix string
	// RepoName is the environment repository under
	// <RegistryPrefix>/envs. Defaults to "default".
	RepoName string
	// SetupRepository is the repository prefix built overlays are pushed
	// under, <prefix>/<name>. Defaults to <RegistryPrefix>/setups.
	SetupRepository string
	NoCache         bool
	// CacheScope keeps the artifacts of one scope from being reused by
	// another; see envspec.ComputeScopedKey.
	CacheScope string
	Secrets    map[string][]byte

	// Root is the root filesystem the steps change, "/" in a build Pod
	// and by default.
	Root string
	// Skip lists paths under Root that are not captured, such as mount points.
	Skip []string
	// PreparedDir is written by the prepare stage only: fetched features
	// and overlay tools. The run stage reads it and must not be able to
	// write it, because the publish stage trusts it.
	PreparedDir string
	// OutputDir is written by the run stage: caches, activation files, and
	// captured layers. It runs user code as root, so the publish stage reads
	// only fixed regular files from it and never paths recorded in it.
	OutputDir string
	// HomeDir is the home of the user Apply runs as: ~/ in userSpace
	// files and step workdirs, and HOME of the steps. Defaults to the home
	// of the current user.
	HomeDir string
	// WorkspaceDir is where Apply writes the userSpace files under
	// /workspace/. Defaults to envspec.DefaultWorkdir.
	WorkspaceDir string
	// ToolsDir holds the pixi, proto, and mise binaries the prepare stage
	// copies into PreparedDir for building overlays; Apply also installs
	// userSpace tools with its mise. Defaults to DefaultToolsDir.
	ToolsDir string
	// ToolDataDir is where Apply installs the userSpace tools, the data
	// directory of their tool manager (MISE_DATA_DIR). The tool manager's
	// default in HomeDir when empty. An environment that keeps nothing in
	// the home sets it to a directory it keeps.
	ToolDataDir string
	// CABundleFile is the CA bundle the overlay tools trust, through
	// SSL_CERT_FILE. Defaults to overlays.CABundle in ToolsDir.
	CABundleFile string
	// Only limits Apply to one part of Spec; Apply replays every part when
	// it is empty. The capture stages ignore it.
	Only ApplyPart
	// StepEnv is the environment every step starts from.
	StepEnv []string
	// RunStep runs a step; RunShellStep when nil.
	RunStep StepRunner

	// ProgressWriter receives the progress events; they are discarded when
	// it is nil.
	ProgressWriter io.Writer
	// LogWriter receives the output of every step; it is discarded when
	// LogWriter is nil.
	LogWriter io.Writer
}

// withDefaults returns opts with every unset field that has a default
// set to it.
func (opts Options) withDefaults() Options {
	opts.RegistryPrefix = strings.TrimRight(strings.TrimSpace(opts.RegistryPrefix), "/")
	if opts.RepoName == "" {
		opts.RepoName = "default"
	}

	if strings.TrimSpace(opts.SetupRepository) == "" && opts.RegistryPrefix != "" {
		opts.SetupRepository = path.Join(opts.RegistryPrefix, "setups")
	}

	if opts.Root == "" {
		opts.Root = "/"
	}

	if opts.OS == "" {
		opts.OS = envspec.OS(runtime.GOOS)
	}

	if opts.WorkspaceDir == "" {
		opts.WorkspaceDir = envspec.DefaultWorkdir
	}

	if opts.ToolsDir == "" {
		opts.ToolsDir = DefaultToolsDir
	}

	if opts.CABundleFile == "" {
		opts.CABundleFile = filepath.Join(opts.ToolsDir, overlays.CABundle)
	}

	if opts.RunStep == nil {
		opts.RunStep = RunShellStep
	}

	if opts.LogWriter == nil {
		opts.LogWriter = io.Discard
	}

	return opts
}

// PublishResult is the result of a build: the immutable ResolvedEnv and the
// structured report.BuildResult ready for /dev/termination-log.
type PublishResult struct {
	ResolvedEnv envspec.ResolvedEnv
	BuildResult report.BuildResult
	CacheHit    bool
}

// PrepareResult is what the prepare stage resolves for the later stages.
type PrepareResult struct {
	BuildKey    string `json:"buildKey,omitempty"`
	ContentHash string `json:"contentHash,omitempty"`
	// BaseRef is the digest-pinned base image.
	BaseRef   string `json:"baseRef,omitempty"`
	EnvRepo   string `json:"envRepo,omitempty"`
	EnvTagRef string `json:"envTagRef,omitempty"`
	// HitDigest is the digest of the artifact the registry already holds.
	HitDigest string `json:"hitDigest,omitempty"`
	// LockMode is how overlay lockfiles resolve in the run stage, which
	// gets no flags of its own for it.
	LockMode       envspec.LockMode       `json:"lockMode,omitempty"`
	Features       []feature.Prepared     `json:"features,omitempty"`
	Overlays       []PreparedOverlay      `json:"overlays,omitempty"`
	PhaseDurations map[report.Phase]int64 `json:"phaseDurations,omitempty"`
	// Error is why the stage failed; later stages skip their work.
	Error string `json:"error,omitempty"`
}

// RunResult is what the run stage produced.
type RunResult struct {
	Steps          []report.BuildStepSummary `json:"steps,omitempty"`
	FailedStep     *report.FailedStep        `json:"failedStep,omitempty"`
	Layer          fslayer.Stats             `json:"layer"`
	ImageEnv       map[string]string         `json:"imageEnv,omitempty"`
	Overlays       []BuiltOverlay            `json:"overlays,omitempty"`
	PhaseDurations map[report.Phase]int64    `json:"phaseDurations,omitempty"`
	Error          string                    `json:"error,omitempty"`
	Cancelled      bool                      `json:"cancelled,omitempty"`
}

// NeedsRun reports whether the run stage has anything to build: the
// environment on a registry miss, or an overlay the registry does not hold.
func (p *PrepareResult) NeedsRun() bool {
	if p.Error != "" {
		return false
	}

	if p.HitDigest == "" {
		return true
	}

	for _, po := range p.Overlays {
		if po.Resolved == nil {
			return true
		}
	}

	return false
}

// Builder builds an EnvSpec by running its steps in the build's own
// root filesystem and pushing what they changed as one layer on the base
// image.
//
// A build Pod runs the stages in separate containers so the user's steps
// never share a container with registry credentials: Prepare and Publish
// talk to the registry, Run runs the steps. Build runs all three in one
// process.
type Builder struct {
	registry RegistryClient
	pusher   ImagePusher
	// overlayBuilders holds the overlays.Builder of every overlay kind
	// built from inline files.
	overlayBuilders *overlays.Registry
}

// New returns a Builder that reads from reg, pushes with pusher, and builds
// overlays with the builders under enva/pkg/builder/overlays. Prepare
// needs reg, and Publish needs pusher when something was built; Run needs
// neither, so both may be nil for it.
func New(reg RegistryClient, pusher ImagePusher) (*Builder, error) {
	overlayBuilders, err := defaultOverlayRegistry()
	if err != nil {
		return nil, fmt.Errorf("register overlay builders: %w", err)
	}

	return &Builder{
		registry:        reg,
		pusher:          pusher,
		overlayBuilders: overlayBuilders,
	}, nil
}

// Build runs Prepare, Run, and Publish in one process.
func (b *Builder) Build(ctx context.Context, opts Options) (*PublishResult, error) {
	if opts.PreparedDir == "" || opts.OutputDir == "" {
		dir, err := os.MkdirTemp("", "rc-setup-*")
		if err != nil {
			return nil, fmt.Errorf("create scratch dir: %w", err)
		}

		defer func() {
			_ = os.RemoveAll(dir)
		}()

		opts.PreparedDir = filepath.Join(dir, "prepared")
		opts.OutputDir = filepath.Join(dir, "output")
	}

	prepared, err := b.Prepare(ctx, opts)
	if err != nil && prepared == nil {
		return nil, err
	}

	var run *RunResult
	if prepared.NeedsRun() {
		run, _ = b.Run(ctx, opts, prepared)
	}

	return b.Publish(ctx, opts, prepared, run)
}
