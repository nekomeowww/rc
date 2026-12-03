package envspec

// DotfilesSpec configures cloning and installing a user dotfiles repository.
type DotfilesSpec struct {
	Repository     string `json:"repository" yaml:"repository" jsonschema:"minLength=1"`
	Ref            string `json:"ref,omitempty" yaml:"ref,omitempty"`
	TargetPath     string `json:"targetPath,omitempty" yaml:"targetPath,omitempty"`
	InstallCommand string `json:"installCommand,omitempty" yaml:"installCommand,omitempty"`
	SecretRef      string `json:"secretRef,omitempty" yaml:"secretRef,omitempty"`
}
