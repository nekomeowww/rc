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

package workspaces

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

const (
	testOSC7577Token   = "dummy-token-replace-me"
	testOSC7577Program = "rcctl"
	testOSC7577Attach  = "attach"
	testOSC7577Process = "proc-1"
)

func TestOSC7577FormatReportMatchesSpecTestVectors(t *testing.T) {
	t.Parallel()

	// Test vectors from https://www.superlogical.com/rex/docs/build/program-resume
	tests := []struct {
		name      string
		pid       int
		timestamp int64
		argv      []string
		want      string
	}{
		{
			name:      "nvim session overview example",
			pid:       74877,
			timestamp: 1795543200,
			argv: []string{
				"nvim",
				"-S",
				"/home/user/.local/state/nvim/sessions/8f2c1d.vim",
			},
			want: "\x1b]7577;pid=74877:time=1795543200:argv=bnZpbQ==,LVM=,L2hvbWUvdXNlci8ubG9jYWwvc3RhdGUvbnZpbS9zZXNzaW9ucy84ZjJjMWQudmlt:mac=9dbb99bfb856749a87563839d7ce9062818d78cf25909db93f309e0cd3b1909b\x1b\\",
		},
		{
			name:      "resume-wrap ssh example",
			pid:       90412,
			timestamp: 1795543200,
			argv: []string{
				"resume-wrap",
				"ssh",
				"devbox",
			},
			want: "\x1b]7577;pid=90412:time=1795543200:argv=cmVzdW1lLXdyYXA=,c3No,ZGV2Ym94:mac=e76149d0ba54a83570ffab0583867dacdfa23928ba9d18604f0badea88b62b65\x1b\\",
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			reporter := NewOSC7577Reporter(testOSC7577Token)
			require.NotNil(t, reporter)

			reporter.pid = testCase.pid
			reporter.now = func() time.Time {
				return time.Unix(testCase.timestamp, 0)
			}

			got, err := reporter.FormatReport(testCase.argv, "")
			require.NoError(t, err)
			assert.Equal(t, testCase.want, got)
		})
	}
}

func TestOSC7577FormatReportWithCWDAndClear(t *testing.T) {
	t.Parallel()

	currentUnix := int64(1795543200)
	reporter := NewOSC7577Reporter(testOSC7577Token)
	require.NotNil(t, reporter)

	reporter.pid = 74877
	reporter.now = func() time.Time {
		return time.Unix(currentUnix, 0)
	}

	argv := BuildAttachResumeCommand([]string{
		"--kubeconfig",
		"/tmp/config",
		"--context",
		"ctx-1",
		"-n",
		"ns-1",
	}, "codex-01")
	require.Equal(t, []string{
		testOSC7577Program,
		"--kubeconfig",
		"/tmp/config",
		"--context",
		"ctx-1",
		"-n",
		"ns-1",
		testOSC7577Attach,
		"codex-01",
	}, argv)

	var buf bytes.Buffer
	require.NoError(t, reporter.Report(&buf, argv, "/workspace/project"))

	expectedBody := "pid=74877:time=1795543200:argv=cmNjdGw=,LS1rdWJlY29uZmln,L3RtcC9jb25maWc=,LS1jb250ZXh0,Y3R4LTE=,LW4=,bnMtMQ==,YXR0YWNo,Y29kZXgtMDE=:cwd=L3dvcmtzcGFjZS9wcm9qZWN0"
	expectedMAC := sha256Hex(expectedBody + ":" + testOSC7577Token)
	assert.Equal(t, "\x1b]7577;"+expectedBody+":mac="+expectedMAC+"\x1b\\", buf.String())

	// Simulate the wall clock stepping backward before Clear; time must stay
	// monotonically non-decreasing so terminals accept the clear report.
	currentUnix = 1795543190

	buf.Reset()
	require.NoError(t, reporter.Clear(&buf))

	expectedClearBody := "pid=74877:time=1795543200:clear=1"
	expectedClearMAC := sha256Hex(expectedClearBody + ":" + testOSC7577Token)
	assert.Equal(t, "\x1b]7577;"+expectedClearBody+":mac="+expectedClearMAC+"\x1b\\", buf.String())
}

func TestOSC7577TokenValidationAndNoOpBehavior(t *testing.T) {
	t.Parallel()

	invalidTokens := []string{
		"",
		strings.Repeat("a", 21),
		strings.Repeat("a", 65),
		"dummy-token-replace:me",
		"dummy-token-replace me",
		"dummy-token-replace/me",
		"dummy-token-replace=me",
	}

	for _, token := range invalidTokens {
		reporter := NewOSC7577Reporter(token)
		assert.Nil(t, reporter, "token %q must be rejected", token)

		var buf bytes.Buffer
		require.NoError(t, reporter.Report(&buf, []string{testOSC7577Program, testOSC7577Attach, testOSC7577Process}, "/tmp"))
		require.NoError(t, reporter.Clear(&buf))
		assert.Empty(t, buf.String())
		assert.Empty(t, reporter.FormatClear())

		seq, err := reporter.FormatReport([]string{testOSC7577Program, testOSC7577Attach, testOSC7577Process}, "/tmp")
		require.NoError(t, err)
		assert.Empty(t, seq)
	}

	validTokens := []string{
		strings.Repeat("a", 22),
		strings.Repeat("Z", 64),
		"AbCdEf0123456789_-abcd",
	}

	for _, token := range validTokens {
		assert.NotNil(t, NewOSC7577Reporter(token), "token %q must be accepted", token)
	}
}

func TestOSC7577RejectsInvalidArgumentsAndPaths(t *testing.T) {
	t.Parallel()

	reporter := NewOSC7577Reporter(testOSC7577Token)
	require.NotNil(t, reporter)

	reporter.pid = 4242
	reporter.now = func() time.Time {
		return time.Unix(1795543200, 0)
	}

	tests := []struct {
		name string
		argv []string
		cwd  string
	}{
		{
			name: "empty argv",
			argv: nil,
		},
		{
			name: "relative argv[0]",
			argv: []string{"./rcctl", testOSC7577Attach, "p1"},
		},
		{
			name: "leading hyphen bare command",
			argv: []string{"-rcctl", testOSC7577Attach, "p1"},
		},
		{
			name: "windows drive relative argv[0]",
			argv: []string{"C:rcctl", testOSC7577Attach, "p1"},
		},
		{
			name: "newline in argv",
			argv: []string{testOSC7577Program, testOSC7577Attach, "p1\nmalicious"},
		},
		{
			name: "c1 control character in argv",
			argv: []string{testOSC7577Program, testOSC7577Attach, "p1\u0085x"},
		},
		{
			name: "invalid utf-8 in argv",
			argv: []string{testOSC7577Program, testOSC7577Attach, string([]byte{0xff, 0xfe})},
		},
		{
			name: "relative cwd",
			argv: []string{testOSC7577Program, testOSC7577Attach, "p1"},
			cwd:  "relative/dir",
		},
		{
			name: "control char in cwd",
			argv: []string{testOSC7577Program, testOSC7577Attach, "p1"},
			cwd:  "/tmp/bad\x1bdir",
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, err := reporter.FormatReport(testCase.argv, testCase.cwd)
			require.Error(t, err)
		})
	}

	// Valid absolute paths on POSIX and Windows.
	for _, program := range []string{
		"/usr/local/bin/rcctl",
		`C:\tools\rcctl.exe`,
		`\\server\share\rcctl.exe`,
	} {
		seq, err := reporter.FormatReport([]string{program, testOSC7577Attach, "p1"}, "")
		require.NoError(t, err, "program %q must be accepted", program)
		assert.NotEmpty(t, seq)
	}
}

func TestBuildAttachResumeCommand(t *testing.T) {
	t.Parallel()

	assert.Nil(t, BuildAttachResumeCommand([]string{"-n", "ns-empty"}, ""))
	assert.Equal(t, []string{
		testOSC7577Program,
		testOSC7577Attach,
		testOSC7577Process,
	}, BuildAttachResumeCommand(nil, testOSC7577Process))
}

func TestEmitOSC7577ResumeSkipsNonTTYStreams(t *testing.T) {
	t.Setenv(OSC7577TokenEnv, testOSC7577Token)

	var out bytes.Buffer

	processClient := &ProcessClient{}
	process := &workspacesv1alpha1.WorkspaceExec{
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TTY: true,
		},
	}
	process.Name = testOSC7577Process
	process.Namespace = "ns-nontty"

	reporter := processClient.emitOSC7577Resume(process, AttachStreams{
		Input:  bytes.NewBufferString("input"),
		Output: &out,
	})
	assert.Nil(t, reporter, "non-TTY streams must not activate OSC 7577 reporting")
	assert.Empty(t, out.String(), "non-TTY stdout must remain completely clean")
}

func sha256Hex(input string) string {
	sum := sha256.Sum256([]byte(input))
	return hex.EncodeToString(sum[:])
}
