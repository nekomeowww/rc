package builder

import (
	"errors"
	"strings"
)

// RegistryConfig is where the capture stages look artifacts up and push
// them, and the credentials they push with.
type RegistryConfig struct {
	// Prefix is Options.RegistryPrefix: environments are pushed under
	// <Prefix>/envs.
	Prefix string `json:"prefix"`
	// RepoName is Options.RepoName.
	RepoName string `json:"repoName,omitempty"`
	// SetupRepository is Options.SetupRepository.
	SetupRepository string `json:"setupRepository,omitempty"`
	// PushCredentialsFile is a Docker config.json holding the credentials
	// the prepare and publish stages use. The run stage must not be able
	// to read it.
	PushCredentialsFile string `json:"pushCredentialsFile,omitempty"`
}

// Validate checks that r names a registry prefix.
func (r *RegistryConfig) Validate() error {
	if strings.TrimSpace(r.Prefix) == "" {
		return errors.New("prefix: must not be empty")
	}

	return nil
}
