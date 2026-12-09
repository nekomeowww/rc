package builder

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

// Config fully describes one run of the builder, Apply or one of the
// Prepare, Run, and Publish stages, as JSON, so a controller can render it
// into a file the run reads. It holds the paths of credentials and build
// secrets, never their contents: they are mounted as files only where the
// stage that needs them runs.
type Config struct {
	// EnvSpec is the environment to apply or build.
	EnvSpec *envspec.EnvSpec `json:"envSpec"`
	// Platform is the platform the run executes on. Apply skips the parts
	// of EnvSpec gated to another OS.
	Platform envspec.PlatformSpec `json:"platform"`
	// LockMode is Options.LockMode.
	LockMode envspec.LockMode `json:"lockMode,omitempty"`
	// Only is Options.Only.
	Only ApplyPart `json:"only,omitempty"`

	// Root is Options.Root.
	Root string `json:"root,omitempty"`
	// Skip is Options.Skip.
	Skip []string `json:"skip,omitempty"`
	// PreparedDir is Options.PreparedDir.
	PreparedDir string `json:"preparedDir,omitempty"`
	// OutputDir is Options.OutputDir.
	OutputDir string `json:"outputDir,omitempty"`
	// HomeDir is Options.HomeDir.
	HomeDir string `json:"homeDir,omitempty"`
	// WorkspaceDir is Options.WorkspaceDir.
	WorkspaceDir string `json:"workspaceDir,omitempty"`
	// ToolsDir is Options.ToolsDir, DefaultToolsDir when empty.
	ToolsDir string `json:"toolsDir,omitempty"`
	// ToolDataDir is Options.ToolDataDir.
	ToolDataDir string `json:"toolDataDir,omitempty"`
	// CABundleFile is Options.CABundleFile.
	CABundleFile string `json:"caBundleFile,omitempty"`

	// Registry is where the capture stages look up and push artifacts.
	// Apply needs it only to fetch Dev Container Features.
	Registry *RegistryConfig `json:"registry,omitempty"`
	// BuildSecretFiles maps the ID of every build secret the EnvSpec
	// references to the file holding its value. Only the run stage and
	// Apply read them, see ReadBuildSecrets.
	BuildSecretFiles map[string]string `json:"buildSecretFiles,omitempty"`
	// CacheScope is Options.CacheScope.
	CacheScope string `json:"cacheScope,omitempty"`
	// NoCache is Options.NoCache.
	NoCache bool `json:"noCache,omitempty"`
}

// Validate checks that c names a valid EnvSpec and platform, a known lock
// mode, a registry prefix when it names a registry, and a file for every
// build secret. It reports every violation, joined with errors.Join.
func (c *Config) Validate() error {
	var errs []error
	if c.EnvSpec == nil {
		errs = append(errs, errors.New("envSpec: must be set"))
	} else {
		err := c.EnvSpec.Validate()
		if err != nil {
			errs = append(errs, fmt.Errorf("envSpec: %w", err))
		}
	}

	if !c.Platform.OS.Valid() {
		errs = append(errs, fmt.Errorf("platform.os: %q is invalid", c.Platform.OS))
	}

	if !c.Platform.Arch.Valid() {
		errs = append(errs, fmt.Errorf("platform.arch: %q is invalid", c.Platform.Arch))
	}

	if c.LockMode != "" && !c.LockMode.Valid() {
		errs = append(errs, fmt.Errorf("lockMode: %q is invalid", c.LockMode))
	}

	if c.Only != "" && !c.Only.Valid() {
		errs = append(errs, fmt.Errorf("only: %q is invalid", c.Only))
	}

	if c.Registry != nil {
		err := c.Registry.Validate()
		if err != nil {
			errs = append(errs, fmt.Errorf("registry.%w", err))
		}
	}

	for _, id := range slices.Sorted(maps.Keys(c.BuildSecretFiles)) {
		if strings.TrimSpace(id) == "" {
			errs = append(errs, errors.New("buildSecretFiles: contains an empty secret ID"))
		}

		if strings.TrimSpace(c.BuildSecretFiles[id]) == "" {
			errs = append(errs, fmt.Errorf("buildSecretFiles[%q]: must name a file", id))
		}
	}

	return errors.Join(errs...)
}

// ReadBuildSecrets reads the value of every build secret from its file.
// Only the run stage and Apply call it: the other stages run where the
// secret files are not mounted.
func (c *Config) ReadBuildSecrets() (map[string][]byte, error) {
	secrets := make(map[string][]byte, len(c.BuildSecretFiles))

	for _, id := range slices.Sorted(maps.Keys(c.BuildSecretFiles)) {
		value, err := os.ReadFile(c.BuildSecretFiles[id])
		if err != nil {
			return nil, fmt.Errorf("read build secret %q: %w", id, err)
		}

		secrets[id] = value
	}

	return secrets, nil
}

// NewOptionsFromConfig returns the Options cfg describes. It reads no
// files: set Options.Secrets from Config.ReadBuildSecrets where the run
// needs them, and the writers and step runner as the caller runs.
func NewOptionsFromConfig(cfg *Config) Options {
	opts := Options{
		Spec:         cfg.EnvSpec,
		OS:           cfg.Platform.OS,
		LockMode:     cfg.LockMode,
		NoCache:      cfg.NoCache,
		CacheScope:   cfg.CacheScope,
		Root:         cfg.Root,
		Skip:         cfg.Skip,
		PreparedDir:  cfg.PreparedDir,
		OutputDir:    cfg.OutputDir,
		HomeDir:      cfg.HomeDir,
		WorkspaceDir: cfg.WorkspaceDir,
		ToolsDir:     cfg.ToolsDir,
		ToolDataDir:  cfg.ToolDataDir,
		CABundleFile: cfg.CABundleFile,
		Only:         cfg.Only,
	}
	if cfg.Registry != nil {
		opts.RegistryPrefix = cfg.Registry.Prefix
		opts.RepoName = cfg.Registry.RepoName
		opts.SetupRepository = cfg.Registry.SetupRepository
	}

	return opts
}
