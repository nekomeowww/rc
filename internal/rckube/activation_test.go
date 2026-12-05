/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package rckube

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	processruntime "github.com/nekomeowww/rc/internal/execution"
)

const (
	testShellBash = "bash"
	testShellZsh  = "zsh"
	testShellDash = "dash"
	testShellPwsh = "pwsh"
)

// testRuntimeActivation has a Home environment and two Prefix environments.
// py, the default, replaces SHARED and EMPTY, which the tests set, and sets
// ONLY_PY, which they leave unset.
func testRuntimeActivation(hookDirectory string) processruntime.RuntimeActivation {
	return processruntime.RuntimeActivation{
		Home: processruntime.Activation{
			Env: []processruntime.ActivationVariable{
				{
					Name:  "HOME_TOOL",
					Value: "it's home",
				},
			},
			PathPrepend: []string{"/home/user/.local/bin"},
			ShellHooks: []processruntime.ActivationShellHook{
				{
					Name:   "home",
					Script: "home_hook=ran\n",
				},
			},
		},
		Environments: []processruntime.EnvironmentActivation{
			{
				Name: "node",
				Activation: processruntime.Activation{
					Env: []processruntime.ActivationVariable{
						{
							Name:  "SHARED",
							Value: "node",
						},
					},
					PathPrepend: []string{"/opt/rc/envs/node/bin"},
				},
			},
			{
				Name:   "py",
				Prefix: "/opt/rc/envs/py",
				Activation: processruntime.Activation{
					Env: []processruntime.ActivationVariable{
						{
							Name:  "SHARED",
							Value: "py",
						},
						{
							Name:  "EMPTY",
							Value: "py",
						},
						{
							Name:  "ONLY_PY",
							Value: "$HOME 'quoted'",
						},
					},
					PathPrepend: []string{
						"/opt/rc/envs/py/bin",
						"/opt/company/bin",
					},
					ShellHooks: []processruntime.ActivationShellHook{
						{Path: filepath.Join(hookDirectory, "pixi.sh")},
						{Path: filepath.Join(hookDirectory, "pixi.ps1")},
						{
							Name:   "aliases",
							Script: "py_inline_hook=ran\n",
						},
					},
				},
			},
		},
		Default: "py",
	}
}

// writeTestActivation writes the activation scripts and the hook files that
// testRuntimeActivation points at, and returns the activation directory.
func writeTestActivation(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	hooks := filepath.Join(root, "hooks")
	require.NoError(t, os.MkdirAll(hooks, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(hooks, "pixi.sh"), []byte("py_path_hook=ran\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(hooks, "pixi.ps1"), []byte("$global:PyPathHook = 'ran'\n"), 0o644))
	directory := filepath.Join(root, ActivationDirectoryName)
	// The host's /etc/bash.bashrc is not part of the activation under test.
	require.NoError(t, writeActivationScripts(directory, testRuntimeActivation(hooks), WithSystemBashrcs()))

	return directory
}

func TestWriteActivationScriptsLayout(t *testing.T) {
	t.Parallel()
	directory := writeTestActivation(t)

	for _, name := range []string{
		"profile.sh",
		"profile.ps1",
		"home/activate.sh",
		"home/activate.ps1",
		"home/hooks.sh",
		"home/hooks.ps1",
		"home/hooks/0.sh",
		"envs/node/activate.sh",
		"envs/node/deactivate.sh",
		"envs/node/activate.ps1",
		"envs/node/deactivate.ps1",
		"envs/py/hooks.sh",
		"envs/py/hooks.ps1",
		"envs/py/hooks/2.sh",
	} {
		assert.FileExists(t, filepath.Join(directory, filepath.FromSlash(name)))
	}
	defaultName, err := os.ReadFile(filepath.Join(directory, "default"))
	require.NoError(t, err)
	assert.Equal(t, "py\n", string(defaultName))
	posixHooks, err := os.ReadFile(filepath.Join(directory, "envs", "py", "hooks.sh"))
	require.NoError(t, err)
	assert.Contains(t, string(posixHooks), "pixi.sh")
	assert.NotContains(t, string(posixHooks), "pixi.ps1")
	powerShellHooks, err := os.ReadFile(filepath.Join(directory, "envs", "py", "hooks.ps1"))
	require.NoError(t, err)
	assert.Contains(t, string(powerShellHooks), "pixi.ps1")
	assert.NotContains(t, string(powerShellHooks), "pixi.sh")
}

// posixActivationTest runs in every POSIX shell under test. It starts from
// PATH=/usr/bin:/bin, SHARED=original, EMPTY set to the empty string, and
// ONLY_PY unset.
const posixActivationTest = `
fail() { printf 'FAIL %s\n' "$*"; exit 1; }
check() { [ "$1" = "$2" ] || fail "$3: got [$1], want [$2]"; }
snapshot() { env | grep -v -e '^_=' -e '^SHLVL=' -e '^PWD=' -e '^OLDPWD=' | LC_ALL=C sort; }

. "$RC_TEST_DIRECTORY/profile.sh"
check "$RC_ENV_ACTIVE" py "default environment"
check "$RC_ENV_PREFIX" /opt/rc/envs/py "prefix of the default"
check "$PATH" "/opt/rc/envs/py/bin:/opt/company/bin:/home/user/.local/bin:/usr/bin:/bin" "PATH with the default"
check "$HOME_TOOL" "it's home" "Home variable"
check "$SHARED" py "replaced variable"
check "$ONLY_PY" "\$HOME 'quoted'" "new variable"
check "$RC_ENV_SAVED_SHARED" original "saved value"
check "${RC_ENV_SAVED_EMPTY+set}" set "saved empty value"
check "${RC_ENV_SAVED_ONLY_PY+set}" "" "saved unset value"
check "${home_hook:-}" ran "Home inline hook"
check "${py_path_hook:-}" ran "py path hook"
check "${py_inline_hook:-}" ran "py inline hook"
check "$(rc_env list)" "  node
* py" "list with py active"

# A child shell keeps the environment it inherits instead of the default.
rc_env activate node
check "$(sh -c '. "$RC_TEST_DIRECTORY/profile.sh"; printf "%s %s" "$RC_ENV_ACTIVE" "$PATH"')" "node /opt/rc/envs/node/bin:/home/user/.local/bin:/usr/bin:/bin" "inherited environment"

rc_env deactivate
check "${RC_ENV_ACTIVE+set}" "" "nothing active after deactivate"
check "$(rc_env list)" "  node
  py" "list with nothing active"
original=$(snapshot)

rc_env activate py
rc_env activate node
check "$RC_ENV_ACTIVE" node "switched environment"
check "${RC_ENV_PREFIX+set}" "" "node has no prefix"
check "$PATH" "/opt/rc/envs/node/bin:/home/user/.local/bin:/usr/bin:/bin" "PATH after switching"
check "$SHARED" node "variable after switching"
check "${ONLY_PY+set}" "" "py variable after switching"
check "${EMPTY}" "" "py variable restored after switching"

if rc_env activate missing 2>"$RC_TEST_STDERR"; then fail "unknown environment succeeded"; fi
check "$(cat "$RC_TEST_STDERR")" "rc-env: unknown environment: missing" "unknown environment message"
check "$RC_ENV_ACTIVE" node "state after an unknown environment"

rc_env deactivate
check "${RC_ENV_PREFIX+set}" "" "no prefix after deactivate"
check "$(snapshot)" "$original" "environment after a round trip"
check "${ONLY_PY+set}" "" "unset variable after a round trip"
check "${EMPTY+set}" set "empty variable after a round trip"
printf 'ok\n'
`

func posixShells(t *testing.T) []string {
	t.Helper()
	if runtime.GOOS == runtimeOSWindows {
		t.Skip("POSIX shells are not part of a Windows runtime")
	}
	var shells []string
	for _, shell := range []string{testShellBash, testShellZsh, "sh", testShellDash} {
		if path, err := exec.LookPath(shell); err == nil {
			shells = append(shells, path)
		}
	}
	if len(shells) == 0 {
		t.Skip("no POSIX shell on PATH")
	}

	return shells
}

func shellEnvironment(directory string) []string {
	return []string{
		"PATH=/usr/bin:/bin",
		"HOME=" + filepath.Dir(directory),
		"RC_TEST_DIRECTORY=" + directory,
		"RC_TEST_STDERR=" + filepath.Join(filepath.Dir(directory), "stderr"),
		"SHARED=original",
		"EMPTY=",
	}
}

func TestActivationScriptsInPOSIXShells(t *testing.T) {
	t.Parallel()
	for _, shell := range posixShells(t) {
		t.Run(filepath.Base(shell), func(t *testing.T) {
			t.Parallel()
			directory := writeTestActivation(t)
			command := exec.Command(shell, "-c", posixActivationTest)
			command.Env = shellEnvironment(directory)
			output, err := command.CombinedOutput()
			require.NoError(t, err, string(output))
			assert.Equal(t, "ok\n", string(output))
		})
	}
}

func TestRCEnvInInteractivePOSIXShells(t *testing.T) {
	t.Parallel()
	interactive := map[string][]string{
		testShellBash: {
			"--norc",
			"-i",
		},
		testShellZsh: {
			"-f",
			"-i",
		},
		"sh":          {"-i"},
		testShellDash: {"-i"},
	}
	for _, shell := range posixShells(t) {
		t.Run(filepath.Base(shell), func(t *testing.T) {
			t.Parallel()
			directory := writeTestActivation(t)
			command := exec.Command(shell, interactive[filepath.Base(shell)]...)
			command.Env = shellEnvironment(directory)
			command.Stdin = strings.NewReader(". \"$RC_TEST_DIRECTORY/profile.sh\"\nrc-env activate node\nrc-env list\nrc-env bogus || echo \"status=$?\"\nexit\n")
			stdout, err := command.Output()
			require.NoError(t, err)
			assert.Contains(t, string(stdout), "* node\n  py\n")
			assert.Contains(t, string(stdout), "status=2")
		})
	}
}

// posixLoginShellTest runs in every POSIX shell under test. A login shell
// such as bash -l inherits RC_ENV_ACTIVE, but Debian's /etc/profile resets
// PATH before profile.d sources profile.sh, so the child starts from a PATH
// without the activation or rc's own directory.
const posixLoginShellTest = `
fail() { printf 'FAIL %s\n' "$*"; exit 1; }
check() { [ "$1" = "$2" ] || fail "$3: got [$1], want [$2]"; }
login() { "$RC_TEST_SHELL" -c 'PATH=/usr/local/bin:/usr/bin:/bin; . "$RC_TEST_DIRECTORY/profile.sh"; '"$1"; }

. "$RC_TEST_DIRECTORY/profile.sh"
activated="/opt/rc/envs/py/bin:/opt/company/bin:/home/user/.local/bin:/opt/rc/bin:/usr/bin:/bin"
check "$PATH" "$activated" "PATH with the default"
check "$(login 'printf "%s %s" "$RC_ENV_ACTIVE" "$PATH"')" "py /opt/rc/envs/py/bin:/opt/company/bin:/home/user/.local/bin:/opt/rc/bin:/usr/local/bin:/usr/bin:/bin" "login shell after a PATH reset"
check "$(login 'printf "%s|%s|%s" "$SHARED" "${py_inline_hook:-}" "$RC_ENV_SAVED_SHARED"')" "py|ran|original" "login shell variables, hooks, and saved values"
check "$(login 'rc_env deactivate; printf "%s %s" "${RC_ENV_ACTIVE+set}" "$SHARED"')" " original" "deactivate in a login shell"
check "$("$RC_TEST_SHELL" -c '. "$RC_TEST_DIRECTORY/profile.sh"; printf "%s" "$PATH"')" "$activated" "child shell without a PATH reset"

rc_env activate node
check "$(login 'printf "%s %s" "$RC_ENV_ACTIVE" "$PATH"')" "node /opt/rc/envs/node/bin:/home/user/.local/bin:/opt/rc/bin:/usr/local/bin:/usr/bin:/bin" "login shell after switching"
check "$(PATH="/opt/rc/envs/node/bin:/usr/bin:/opt/rc/envs/node/bin:/bin" "$RC_TEST_SHELL" -c '. "$RC_TEST_DIRECTORY/profile.sh"; printf "%s" "$PATH"')" "/opt/rc/envs/node/bin:/home/user/.local/bin:/opt/rc/bin:/usr/bin:/bin" "deduplicated PATH"
printf 'ok\n'
`

func TestActivationScriptsInLoginPOSIXShells(t *testing.T) {
	t.Parallel()
	for _, shell := range posixShells(t) {
		t.Run(filepath.Base(shell), func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			hooks := filepath.Join(root, "hooks")
			require.NoError(t, os.MkdirAll(hooks, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(hooks, "pixi.sh"), []byte("py_path_hook=ran\n"), 0o644))
			directory := filepath.Join(root, ActivationDirectoryName)
			require.NoError(t, writeActivationScripts(directory, testRuntimeActivation(hooks), WithRCPath("/opt/rc/bin")))
			command := exec.Command(shell, "-c", posixLoginShellTest)
			command.Env = append(shellEnvironment(directory), "RC_TEST_SHELL="+shell)
			output, err := command.CombinedOutput()
			require.NoError(t, err, string(output))
			assert.Equal(t, "ok\n", string(output))
		})
	}
}

func TestProfileSourcesBashrcInALoginBashWithoutProfiles(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == runtimeOSWindows {
		t.Skip("POSIX shells are not part of a Windows runtime")
	}
	bash, err := exec.LookPath(testShellBash)
	if err != nil {
		t.Skip("bash is not on PATH")
	}
	tests := []struct {
		name    string
		profile string
		want    string
	}{
		{
			name: "without a profile, as Debian's default ~/.profile would",
			want: "bashrc=ran",
		},
		{
			name:    "with ~/.profile, which decides itself",
			profile: ".profile",
			want:    "bashrc=",
		},
		{
			name:    "with ~/.bash_profile",
			profile: ".bash_profile",
			want:    "bashrc=",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			directory := writeTestActivation(t)
			home := filepath.Dir(directory)
			require.NoError(t, os.WriteFile(filepath.Join(home, ".bashrc"), []byte("bashrc_ran=ran\n"), 0o644))
			if tt.profile != "" {
				require.NoError(t, os.WriteFile(filepath.Join(home, tt.profile), []byte("# empty\n"), 0o644))
			}
			// /etc/profile is skipped; the login shell sources profile.sh as
			// /etc/profile.d would.
			command := exec.Command(bash, "--noprofile", "--norc", "--login", "-i")
			command.Env = shellEnvironment(directory)
			command.Stdin = strings.NewReader(". \"$RC_TEST_DIRECTORY/profile.sh\"\necho \"bashrc=${bashrc_ran-}\"\nexit\n")
			output, err := command.Output()
			require.NoError(t, err)
			assert.Contains(t, string(output), tt.want+"\n")
		})
	}
}

// unsetForTest unsets variables that the test or the code under test sets,
// and restores them when the test ends.
func unsetForTest(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
}

func TestActivateProcessEnvironmentMatchesTheScripts(t *testing.T) {
	shells := posixShells(t)
	directory := writeTestActivation(t)
	for _, variable := range shellEnvironment(directory) {
		name, value, _ := strings.Cut(variable, "=")
		t.Setenv(name, value)
	}
	unsetForTest(t, "ENV", "ONLY_PY", "HOME_TOOL", "RC_ENV_ACTIVE", "RC_ENV_PREFIX", "RC_ENV_HOME_ACTIVE", "RC_ENV_SAVED_SHARED", "RC_ENV_SAVED_EMPTY", "RC_ENV_SAVED_ONLY_PY", "RC_ENV_SAVED_PATH")

	require.NoError(t, activateProcessEnvironment(directory, testRuntimeActivation(filepath.Join(filepath.Dir(directory), "hooks"))))

	assert.Equal(t, "py", os.Getenv("RC_ENV_ACTIVE"))
	assert.Equal(t, "/opt/rc/envs/py", os.Getenv("RC_ENV_PREFIX"))
	assert.Equal(t, "1", os.Getenv("RC_ENV_HOME_ACTIVE"))
	assert.Equal(t, filepath.Join(directory, ProfileScriptName), os.Getenv("ENV"))
	assert.Equal(t, "/opt/rc/envs/py/bin:/opt/company/bin:/home/user/.local/bin:/usr/bin:/bin", os.Getenv("PATH"))
	// A shell started from this environment applies them again, and
	// deactivating restores what the process had before the default.
	script := `
. "$RC_TEST_DIRECTORY/profile.sh"
printf '%s|%s|%s|' "$py_inline_hook" "$home_hook" "$HOME_TOOL"
rc_env deactivate
printf '%s|%s|%s|%s' "$PATH" "$SHARED" "${EMPTY+set}" "${ONLY_PY+set}"
`
	for _, shell := range shells {
		output, err := exec.Command(shell, "-c", script).Output()
		require.NoError(t, err)
		assert.Equal(t, "ran|ran|it's home|/home/user/.local/bin:/usr/bin:/bin|original|set|", string(output), shell)
	}
}

func TestActivationScriptsInPowerShell(t *testing.T) {
	t.Parallel()
	pwsh, err := exec.LookPath(testShellPwsh)
	if err != nil {
		t.Skip("pwsh is not on PATH; the PowerShell scripts are only rendered")
	}
	directory := writeTestActivation(t)
	script := `
$ErrorActionPreference = 'Stop'
function Check($Got, $Want, $What) { if ($Got -cne $Want) { throw "${What}: got [$Got], want [$Want]" } }
# pwsh puts its own directory in front of PATH when it starts.
$originalPath = $env:PATH
. (Join-Path $env:RC_TEST_DIRECTORY 'profile.ps1')
Check $env:RC_ENV_ACTIVE 'py' 'default environment'
Check $env:RC_ENV_PREFIX '/opt/rc/envs/py' 'prefix of the default'
Check $env:SHARED 'py' 'replaced variable'
Check $env:RC_ENV_SAVED_SHARED 'original' 'saved value'
Check $global:PyPathHook 'ran' 'py PowerShell hook'
Check ((rc-env list) -join ',') '  node,* py' 'list'
rc-env activate node
Check $env:SHARED 'node' 'variable after switching'
Check (Test-Path Env:ONLY_PY) $false 'py variable after switching'
rc-env activate missing 2>$null
Check $LASTEXITCODE 1 'unknown environment status'
Check $env:RC_ENV_ACTIVE 'node' 'state after an unknown environment'
rc-env deactivate
Check (Test-Path Env:RC_ENV_PREFIX) $false 'no prefix after deactivate'
Check $env:SHARED 'original' 'variable after a round trip'
Check (Test-Path Env:RC_ENV_ACTIVE) $false 'nothing active'
Check $env:PATH ('/home/user/.local/bin' + [IO.Path]::PathSeparator + $originalPath) 'PATH after a round trip'
'ok'
`
	command := exec.Command(pwsh, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script)
	command.Env = shellEnvironment(directory)
	var stderr strings.Builder
	command.Stderr = &stderr
	output, err := command.Output()
	require.NoError(t, err, stderr.String())
	assert.Equal(t, "rc-env: unknown environment: missing", strings.TrimSpace(stderr.String()))
	assert.Equal(t, "ok", strings.TrimSpace(string(output)))
}

func TestPrepareActivation(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PATH", "/usr/bin")
	unsetForTest(t, "ENV", "RC_ENV_ACTIVE", "RC_ENV_HOME_ACTIVE", "RC_ENV_SAVED_PATH")
	path := filepath.Join(root, "activation.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"home":{"pathPrepend":["/home/user/bin"]},"environments":[{"name":"py","activation":{"pathPrepend":["/opt/rc/envs/py/bin"]}}],"default":"py"}`), 0o644))

	require.NoError(t, PrepareActivation(path, filepath.Join(root, ActivationDirectoryName)))

	assert.FileExists(t, filepath.Join(root, ActivationDirectoryName, "envs", "py", "activate.sh"))
	assert.Equal(t, "py", os.Getenv("RC_ENV_ACTIVE"))
	assert.Equal(t, strings.Join([]string{
		"/opt/rc/envs/py/bin",
		"/home/user/bin",
		"/usr/bin",
	}, string(os.PathListSeparator)), os.Getenv("PATH"))
}

func TestPrepareActivationRejectsAnInvalidDocument(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, "activation.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"default":"missing"}`), 0o644))

	err := PrepareActivation(path, filepath.Join(root, ActivationDirectoryName))

	require.ErrorContains(t, err, "default environment missing is not a Prefix environment of the runtime")
	assert.NoDirExists(t, filepath.Join(root, ActivationDirectoryName))
}

func TestActivateShell(t *testing.T) {
	t.Parallel()
	directory := filepath.FromSlash("/run/rc/env")
	bashrc := filepath.Join(directory, ShellDirectoryName, bashStartupFileName)
	for _, tt := range []struct {
		name        string
		command     []string
		environment map[string]string
		want        []string
		wantEnv     map[string]string
	}{
		{
			name:    "an interactive bash reads the shell directory's bashrc",
			command: []string{"/bin/" + testShellBash, "-i"},
			want:    []string{"/bin/" + testShellBash, "--rcfile", bashrc, "-i"},
			wantEnv: map[string]string{},
		},
		{
			name:    "a bash running a command is left alone",
			command: []string{testShellBash, "-c", "make"},
			want:    []string{testShellBash, "-c", "make"},
			wantEnv: map[string]string{},
		},
		{
			name:    "a login bash, which ignores --rcfile, is left alone",
			command: []string{testShellBash, "-l"},
			want:    []string{testShellBash, "-l"},
			wantEnv: map[string]string{},
		},
		{
			name:        "an interactive zsh reads a ZDOTDIR that reads the user's",
			command:     []string{testShellZsh},
			environment: map[string]string{"ZDOTDIR": "/home/user/.config/zsh"},
			want:        []string{testShellZsh},
			wantEnv: map[string]string{
				"ZDOTDIR":           filepath.Join(directory, ShellDirectoryName, zshDirectoryName),
				userZdotdirVariable: "/home/user/.config/zsh",
			},
		},
		{
			name:    "PowerShell dot-sources profile.ps1",
			command: []string{testShellPwsh, "-NoLogo"},
			want:    []string{testShellPwsh, "-NoLogo", "-NoExit", "-Command", ". '" + filepath.Join(directory, PowerShellProfileScriptName) + "'"},
			wantEnv: map[string]string{},
		},
		{
			name:    "PowerShell running a script is left alone",
			command: []string{testShellPwsh, "-File", "build.ps1"},
			want:    []string{testShellPwsh, "-File", "build.ps1"},
			wantEnv: map[string]string{},
		},
		{
			name:    "sh reads profile.sh through ENV instead",
			command: []string{"sh"},
			want:    []string{"sh"},
			wantEnv: map[string]string{},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			argv, environment := ActivateShell(directory, tt.command, tt.environment)

			assert.Equal(t, tt.want, argv)
			assert.Equal(t, tt.wantEnv, environment)
		})
	}
}

// TestActivationInShellsRCKubeStarts runs the activation checks in the
// interactive shells rc-kube starts, in a home without startup files and
// without the image's /etc/profile.d stub: bash and zsh read rc-kube's
// startup files through ActivateShell, and sh and dash read profile.sh
// through ENV, which activateProcessEnvironment sets.
func TestActivationInShellsRCKubeStarts(t *testing.T) {
	t.Parallel()
	for _, shell := range posixShells(t) {
		t.Run(filepath.Base(shell), func(t *testing.T) {
			t.Parallel()
			directory := writeTestActivation(t)
			argv, overrides := ActivateShell(directory, []string{shell, "-i"}, nil)
			environment := shellEnvironment(directory)
			switch filepath.Base(shell) {
			case "sh", testShellDash:
				environment = append(environment, "ENV="+filepath.Join(directory, ProfileScriptName))
			}
			for name, value := range overrides {
				environment = append(environment, name+"="+value)
			}
			command := exec.Command(argv[0], argv[1:]...)
			command.Env = environment
			command.Dir = filepath.Dir(directory)
			command.Stdin = strings.NewReader(posixActivationTest + "\nexit 0\n")

			stdout, err := command.Output()

			require.NoError(t, err, string(stdout))
			assert.Contains(t, string(stdout), "ok\n")
		})
	}
}

// TestShellsRCKubeStartsReadTheUsersStartupFiles keeps the user's own bash
// and zsh startup files, and the user's ZDOTDIR for later startup files and
// child shells.
func TestShellsRCKubeStartsReadTheUsersStartupFiles(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		shell   string
		startup string
	}{
		{
			shell:   testShellBash,
			startup: ".bashrc",
		},
		{
			shell:   testShellZsh,
			startup: ".zshrc",
		},
	} {
		t.Run(tt.shell, func(t *testing.T) {
			t.Parallel()
			shell, err := exec.LookPath(tt.shell)
			if err != nil || runtime.GOOS == runtimeOSWindows {
				t.Skipf("%s is not installed", tt.shell)
			}
			directory := writeTestActivation(t)
			home := filepath.Dir(directory)
			require.NoError(t, os.WriteFile(filepath.Join(home, tt.startup), []byte("user_startup=ran\n"), 0o600))
			argv, overrides := ActivateShell(directory, []string{shell, "-i"}, nil)
			command := exec.Command(argv[0], argv[1:]...)
			command.Env = shellEnvironment(directory)
			for name, value := range overrides {
				command.Env = append(command.Env, name+"="+value)
			}
			command.Stdin = strings.NewReader("printf 'startup=%s zdotdir=%s active=%s\\n' \"${user_startup-}\" \"${ZDOTDIR-}\" \"${RC_ENV_ACTIVE-}\"\nexit 0\n")

			stdout, err := command.Output()

			require.NoError(t, err)
			assert.Contains(t, string(stdout), "startup=ran zdotdir= active=py\n", "the user's file, the restored ZDOTDIR, and the default environment")
		})
	}
}

func TestShellBashrcReadsTheFirstSystemBashrc(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	directory := filepath.Join(root, ActivationDirectoryName)
	require.NoError(t, writeActivationScripts(directory, testRuntimeActivation(root), WithSystemBashrcs("/etc/bash.bashrc", "/etc/bashrc")))

	bashrc, err := os.ReadFile(filepath.Join(directory, ShellDirectoryName, bashStartupFileName))
	require.NoError(t, err)

	assert.Contains(t, string(bashrc), "if [ -r '/etc/bash.bashrc' ]; then . '/etc/bash.bashrc'\nelif [ -r '/etc/bashrc' ]; then . '/etc/bashrc'\nfi\n")
}
