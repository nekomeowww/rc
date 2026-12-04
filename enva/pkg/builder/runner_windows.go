//go:build windows

package builder

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"os/exec"
	"unicode/utf16"

	"github.com/nekomeowww/rc/enva/pkg/builder/step"
)

// powerShellPrelude makes a script stop at its first error, as sh -e
// does: a failing cmdlet through $ErrorActionPreference, a failing native
// command through $PSNativeCommandUseErrorActionPreference (PowerShell
// 7.3 and later; Windows PowerShell 5.1 ignores it, so the exit code of the
// script's last native command decides there).
// Reference: about_Preference_Variables,
// https://learn.microsoft.com/en-us/powershell/module/microsoft.powershell.core/about/about_preference_variables
const powerShellPrelude = "$ErrorActionPreference = 'Stop'\n" +
	"$PSNativeCommandUseErrorActionPreference = $true\n" +
	"$ProgressPreference = 'SilentlyContinue'\n"

// powerShellEpilogue exits with the exit code of the last native command,
// which -Command otherwise reduces to 0 or 1.
const powerShellEpilogue = "\nif ($LASTEXITCODE) { exit $LASTEXITCODE }\n"

// RunShellStep is not available outside Unix: setups only run in Linux
// build Pods.
func RunShellStep(context.Context, step.Step, []string, io.Writer) error {
	return errors.New("in-place setup steps only run on Unix")
}

// RunHostStep runs a step on the current host for Apply: Args directly, or
// Script with PowerShell (pwsh when installed, Windows PowerShell
// otherwise), in the step's directory or the caller's.
//
// TODO: stop what a step leaves running, as RunHostStep does on Unix with
// the process group, by running the step in a Job Object; do it when a
// Windows replay step is found to leave processes behind.
func RunHostStep(ctx context.Context, s step.Step, env []string, out io.Writer) error {
	args := s.Args
	if len(args) == 0 {
		shell := "powershell.exe"
		if _, err := exec.LookPath("pwsh.exe"); err == nil {
			shell = "pwsh.exe"
		}
		args = []string{
			shell,
			"-NoLogo",
			"-NoProfile",
			"-NonInteractive",
			"-ExecutionPolicy",
			"Bypass",
			"-EncodedCommand",
			encodePowerShell(powerShellPrelude + s.Script + powerShellEpilogue),
		}
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = s.Dir
	cmd.Env = env
	cmd.Stdout = out
	cmd.Stderr = out

	return cmd.Run()
}

// encodePowerShell encodes script for -EncodedCommand, base64 of its
// UTF-16LE bytes, so it reaches PowerShell without command-line quoting.
func encodePowerShell(script string) string {
	units := utf16.Encode([]rune(script))
	raw := make([]byte, 0, 2*len(units))
	for _, u := range units {
		raw = binary.LittleEndian.AppendUint16(raw, u)
	}

	return base64.StdEncoding.EncodeToString(raw)
}
