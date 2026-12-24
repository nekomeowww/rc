//go:build windows

package podlayout

import (
	"encoding/base64"
	"encoding/binary"
	"unicode/utf16"
)

// TODO: two definitions of the Windows Pod layout disagree on the home
// directory: this compile-time layout uses C:\home\agent, and the manager's
// run-time layout for windows targets in internal/k8s/podspec (Resolve in
// platform.go) uses /home/agent. Merging both into one per-OS layout changes
// behavior on one side, so it waits for an owner decision on which path a
// Windows runtime Pod uses.
func current() Runtime {
	return Runtime{
		Home:      `C:\home\agent`,
		Workspace: `C:\workspace`,
		Run:       `C:\run\rc`,
		Endpoint:  `\\.\pipe\rc-kube`,
	}
}

func scriptCommand(script string) []string {
	words := utf16.Encode([]rune("$ErrorActionPreference = 'Stop'; & {\n" + script + "\n}; if ($LASTEXITCODE) { exit $LASTEXITCODE }"))
	data := make([]byte, len(words)*2)
	for i, word := range words {
		binary.LittleEndian.PutUint16(data[i*2:], word)
	}
	return []string{"powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(data)}
}
