package rcctl

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	helpArgument       = "--help"
	execCommandName    = "exec"
	devicesCommandName = "devices"
)

func TestCommandTreeContainsAgentCredentialImport(t *testing.T) {
	t.Parallel()

	command := NewCommand()
	output := new(bytes.Buffer)
	command.SetOut(output)
	command.SetErr(output)
	command.SetArgs([]string{"credentials", "import", helpArgument})

	require.NoError(t, command.Execute(), "render import command help")
	assert.Contains(t, output.String(), "--type string")
	assert.Contains(t, output.String(), "--agent string")
	assert.Contains(t, output.String(), "--file string")
	assert.Contains(t, output.String(), "--hostname string")
	assert.Contains(t, output.String(), "--name string")
	assert.Contains(t, output.String(), "--kubeconfig string")
	assert.Contains(t, output.String(), "--context string")
	assert.Contains(t, output.String(), "--namespace string")
}

func TestCommandTreeContainsRepositoryExec(t *testing.T) {
	t.Parallel()

	command := NewCommand()
	output := new(bytes.Buffer)
	command.SetOut(output)
	command.SetErr(output)
	command.SetArgs([]string{"repo", execCommandName, helpArgument})

	require.NoError(t, command.Execute(), "render Repository Exec command help")
	assert.Contains(t, output.String(), "exec REPOSITORY -- COMMAND [ARG...]")
	assert.Contains(t, output.String(), "--wait")
}

func TestCommandTreeContainsWorktreeExecAndDelete(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		arguments []string
		expected  string
	}{
		"Exec":   {arguments: []string{"worktree", execCommandName, helpArgument}, expected: "exec WORKTREE -- COMMAND [ARG...]"},
		"Delete": {arguments: []string{"worktree", "delete", helpArgument}, expected: "delete NAME"},
	}
	for name, testCase := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			command := NewCommand()
			output := new(bytes.Buffer)
			command.SetOut(output)
			command.SetErr(output)
			command.SetArgs(testCase.arguments)

			require.NoError(t, command.Execute(), "render Worktree command help")
			assert.Contains(t, output.String(), testCase.expected)
		})
	}
}

func TestCommandTreeContainsRepositoryClone(t *testing.T) {
	t.Parallel()

	command := NewCommand()
	output := new(bytes.Buffer)
	command.SetOut(output)
	command.SetErr(output)
	command.SetArgs([]string{"repo", "clone", helpArgument})

	require.NoError(t, command.Execute(), "render Repository Clone command help")
	assert.Contains(t, output.String(), "clone URL")
	assert.Contains(t, output.String(), "--storage-class string")
	assert.Contains(t, output.String(), "--size string")
	assert.Contains(t, output.String(), "--ref string")
	assert.Contains(t, output.String(), "--credential-ref string")
	assert.Contains(t, output.String(), "--name string")
}

func TestCommandTreeContainsWorkspaceRuntimeCommands(t *testing.T) {
	t.Parallel()

	command := NewCommand()
	output := new(bytes.Buffer)
	command.SetOut(output)
	command.SetErr(output)
	command.SetArgs([]string{helpArgument})

	require.NoError(t, command.Execute(), "render root help")
	assert.Contains(t, output.String(), "env")
	assert.Contains(t, output.String(), "workspace")

	for _, name := range []string{"run", "exec", "ps", "attach", "logs", "stop", "inspect", "rm"} {
		found, _, err := command.Find([]string{name})
		require.NoError(t, err)
		assert.Equal(t, name, found.Name())
	}

	_, _, err := command.Find([]string{"agent"})
	require.Error(t, err, "remove the agent command group")
}

func TestCommandTreeContainsGPUFlags(t *testing.T) {
	t.Parallel()

	testCases := map[string][]string{
		"WorkspaceCreate": {"workspace", "create", helpArgument},
		"Run":             {"run", helpArgument},
		"Exec":            {"exec", helpArgument},
	}
	for name, arguments := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			command := NewCommand()
			output := new(bytes.Buffer)
			command.SetOut(output)
			command.SetErr(output)
			command.SetArgs(arguments)

			require.NoError(t, command.Execute(), "render command help")
			assert.Contains(t, output.String(), "--gpu uint32", "show the GPU count flag")
			assert.Contains(t, output.String(), "--gpu-vram string", "show the GPU VRAM flag")
			assert.Contains(t, output.String(), "--gpu-resource stringArray", "show the repeatable low-level resource flag")
		})
	}
}

func TestCommandTreeContainsDevices(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		arguments []string
		expected  []string
	}{
		"Group": {
			arguments: []string{devicesCommandName, helpArgument},
			expected: []string{
				"list-possible",
				"port-forward",
				"button",
				"fold",
				"rotate",
			},
		},
		"Create": {
			arguments: []string{devicesCommandName, "create", helpArgument},
			expected: []string{
				"--definition",
				"--fidelity",
				"--gpu-vram",
				"--size",
				"--idle-timeout",
			},
		},
		"List": {
			arguments: []string{devicesCommandName, "list", helpArgument},
			expected: []string{
				"--all-namespaces",
				"--output",
				"wide",
			},
		},
		"PortForward": {
			arguments: []string{devicesCommandName, "port-forward", helpArgument},
			expected: []string{
				"port-forward NAME [ENDPOINT|LOCAL:REMOTE|PORT]",
				"--local-port",
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			command := NewCommand()
			output := new(bytes.Buffer)
			command.SetOut(output)
			command.SetErr(output)
			command.SetArgs(tc.arguments)

			require.NoError(t, command.Execute(), "render devices command help")

			for _, snippet := range tc.expected {
				assert.Contains(t, output.String(), snippet)
			}
		})
	}
}

func TestMaintenanceCommandsRegistered(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"doctor"} {
		command := NewCommand()
		output := new(bytes.Buffer)
		command.SetOut(output)
		command.SetArgs([]string{name, "--help"})
		require.NoError(t, command.Execute())
		assert.Contains(t, output.String(), name)
	}
}
