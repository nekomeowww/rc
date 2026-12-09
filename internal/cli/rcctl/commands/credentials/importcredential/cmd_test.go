package importcredential

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/cli/rcctl/kubeconfig"
)

const (
	testGitHubCredentialType = string(credentialTypeGitHub)
	testGitHubHostname       = defaultGitHubHost
)

func TestValidateAcceptsGitHubImportWithoutFile(t *testing.T) {
	t.Parallel()

	options := options{
		credentialType: testGitHubCredentialType,
		hostname:       testGitHubHostname,
		name:           "github-com",
	}

	require.NoError(t, options.validate())
}

func TestValidateRejectsFileForGitHubImport(t *testing.T) {
	t.Parallel()

	options := options{
		credentialType: testGitHubCredentialType,
		hostname:       testGitHubHostname,
		file:           "token.txt",
	}

	assert.EqualError(t, options.validate(), "flag --file is only supported with --type agent or process")
}

func TestImportCommandAcceptsGitHubFlags(t *testing.T) {
	t.Parallel()

	command := NewCommand(kubeconfig.NewFlags())
	require.NoError(t, command.ParseFlags([]string{
		"--type", testGitHubCredentialType,
		"--hostname", "github.example.com",
		"--name", "github-enterprise",
	}))
	require.NoError(t, command.Args(command, command.Flags().Args()))
}

func TestValidateAcceptsProcessCredentialMountPaths(t *testing.T) {
	t.Parallel()

	for name, mountPath := range map[string]string{
		"POSIX":   "/home/agent/.tool/credentials.json",
		"Windows": `C:\home\agent\.tool\credentials.json`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.NoError(t, (options{
				credentialType: string(credentialTypeProcess),
				name:           "tool-auth",
				file:           "/tmp/credentials.json",
				mountPath:      mountPath,
				environment:    []string{"TOOL_HOME=/home/agent/.tool"},
			}).validate())
		})
	}
}

func TestParseCredentialEnvironmentDoesNotEchoSecretValue(t *testing.T) {
	t.Parallel()

	const secretLiteral = "sk-synthetic-secret-value"

	_, err := parseCredentialEnvironment([]string{secretLiteral})
	require.Error(t, err)
	require.NotContains(t, err.Error(), secretLiteral)
}
