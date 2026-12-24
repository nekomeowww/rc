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
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// OSC7577TokenEnv is the per-PTY token set by terminals supporting the
	// Program Resume Protocol (OSC 7577).
	// Spec: https://www.superlogical.com/rex/docs/build/program-resume
	OSC7577TokenEnv = "OSC7577_TOKEN"

	osc7577MinTokenLength = 22
	osc7577MaxTokenLength = 64
	osc7577Prefix         = "\x1b]7577;"
	osc7577Terminator     = "\x1b\\"
)

// OSC7577Reporter formats and emits OSC 7577 Program Resume Protocol sequences
// signed with the terminal's per-PTY token. A nil receiver is a safe no-op.
type OSC7577Reporter struct {
	token    string
	pid      int
	now      func() time.Time
	lastTime int64
}

// NewOSC7577Reporter constructs a reporter for token, returning nil if token is
// missing or fails the OSC 7577 token format rules (22-64 chars of [A-Za-z0-9_-]).
func NewOSC7577Reporter(token string) *OSC7577Reporter {
	if !isValidOSC7577Token(token) {
		return nil
	}

	return &OSC7577Reporter{
		token: token,
		pid:   os.Getpid(),
		now:   time.Now,
	}
}

// NewOSC7577ReporterFromEnv constructs a reporter from OSC7577_TOKEN, returning
// nil when the variable is unset or invalid.
func NewOSC7577ReporterFromEnv() *OSC7577Reporter {
	return NewOSC7577Reporter(os.Getenv(OSC7577TokenEnv))
}

// BuildAttachResumeCommand builds an rcctl attach argv suitable for OSC 7577
// reporting, preserving explicit cluster/namespace flags.
func BuildAttachResumeCommand(connectionArgs []string, processName string) []string {
	if processName == "" {
		return nil
	}

	argv := make([]string, 0, len(connectionArgs)+3)
	argv = append(argv, "rcctl")
	argv = append(argv, connectionArgs...)
	argv = append(argv, "attach", processName)

	return argv
}

// FormatReport builds an OSC 7577 resume sequence for argv and optional
// absolute cwd. Returns an empty string when reporter is nil.
func (reporter *OSC7577Reporter) FormatReport(argv []string, cwd string) (string, error) {
	if reporter == nil {
		return "", nil
	}

	if reporter.pid <= 0 {
		return "", errors.New("osc7577: pid must be positive")
	}

	if len(argv) == 0 {
		return "", errors.New("osc7577: argv must not be empty")
	}

	if !isValidOSC7577Program(argv[0]) {
		return "", fmt.Errorf("osc7577: argv[0] %q must be a bare command name or absolute path", argv[0])
	}

	encodedArgs := make([]string, len(argv))
	for i, arg := range argv {
		if !isValidOSC7577Text(arg) {
			return "", fmt.Errorf("osc7577: argv[%d] contains invalid UTF-8 or control characters", i)
		}

		encodedArgs[i] = base64.StdEncoding.EncodeToString([]byte(arg))
	}

	if cwd != "" {
		if !isAbsoluteOSC7577Path(cwd) {
			return "", fmt.Errorf("osc7577: cwd %q must be an absolute path", cwd)
		}

		if !isValidOSC7577Text(cwd) {
			return "", errors.New("osc7577: cwd contains invalid UTF-8 or control characters")
		}
	}

	timestamp := reporter.nextTimestamp()

	var b strings.Builder
	b.WriteString("pid=")
	b.WriteString(strconv.Itoa(reporter.pid))
	b.WriteString(":time=")
	b.WriteString(strconv.FormatInt(timestamp, 10))
	b.WriteString(":argv=")
	b.WriteString(strings.Join(encodedArgs, ","))

	if cwd != "" {
		b.WriteString(":cwd=")
		b.WriteString(base64.StdEncoding.EncodeToString([]byte(cwd)))
	}

	return reporter.signAndFrame(b.String()), nil
}

// FormatClear builds an OSC 7577 clear=1 sequence for the reporter's pid.
// Returns an empty string when reporter is nil.
func (reporter *OSC7577Reporter) FormatClear() string {
	if reporter == nil || reporter.pid <= 0 {
		return ""
	}

	timestamp := reporter.nextTimestamp()
	body := "pid=" + strconv.Itoa(reporter.pid) + ":time=" + strconv.FormatInt(timestamp, 10) + ":clear=1"

	return reporter.signAndFrame(body)
}

// Report writes an OSC 7577 resume sequence to w. It is a no-op when reporter
// or w is nil.
func (reporter *OSC7577Reporter) Report(w io.Writer, argv []string, cwd string) error {
	if reporter == nil || w == nil {
		return nil
	}

	sequence, err := reporter.FormatReport(argv, cwd)
	if err != nil {
		return err
	}

	_, err = io.WriteString(w, sequence)
	if err != nil {
		return fmt.Errorf("write osc7577 report: %w", err)
	}

	return nil
}

// Clear writes an OSC 7577 clear=1 sequence to w. It is a no-op when reporter
// or w is nil.
func (reporter *OSC7577Reporter) Clear(w io.Writer) error {
	if reporter == nil || w == nil {
		return nil
	}

	sequence := reporter.FormatClear()
	if sequence == "" {
		return nil
	}

	_, err := io.WriteString(w, sequence)
	if err != nil {
		return fmt.Errorf("write osc7577 clear: %w", err)
	}

	return nil
}

func (reporter *OSC7577Reporter) nextTimestamp() int64 {
	nowFunc := reporter.now
	if nowFunc == nil {
		nowFunc = time.Now
	}

	timestamp := max(nowFunc().Unix(), 1, reporter.lastTime)
	reporter.lastTime = timestamp

	return timestamp
}

func (reporter *OSC7577Reporter) signAndFrame(body string) string {
	// Per the OSC 7577 specification, mac is plain SHA-256(body + ":" + token),
	// not HMAC, encoded as 64 lowercase hex characters.
	hasher := sha256.New()
	_, _ = hasher.Write([]byte(body))
	_, _ = hasher.Write([]byte{':'})
	_, _ = hasher.Write([]byte(reporter.token))
	mac := hex.EncodeToString(hasher.Sum(nil))

	return osc7577Prefix + body + ":mac=" + mac + osc7577Terminator
}

func isValidOSC7577Token(token string) bool {
	if len(token) < osc7577MinTokenLength || len(token) > osc7577MaxTokenLength {
		return false
	}

	for i := range len(token) {
		ch := token[i]

		isAlphaNum := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9')
		if !isAlphaNum && ch != '_' && ch != '-' {
			return false
		}
	}

	return true
}

func isValidOSC7577Text(value string) bool {
	if !utf8.ValidString(value) {
		return false
	}

	for _, char := range value {
		if char <= 0x1f || char == 0x7f || (char >= 0x80 && char <= 0x9f) {
			return false
		}
	}

	return true
}

func isValidOSC7577Program(program string) bool {
	if program == "" {
		return false
	}

	if isAbsoluteOSC7577Path(program) {
		return true
	}

	if strings.HasPrefix(program, "-") {
		return false
	}

	if strings.ContainsAny(program, `/\`) {
		return false
	}

	// Reject Windows drive-relative paths like "C:foo".
	if len(program) >= 2 && isASCIILetter(program[0]) && program[1] == ':' {
		return false
	}

	return true
}

func isAbsoluteOSC7577Path(path string) bool {
	if strings.HasPrefix(path, "/") {
		return true
	}

	if strings.HasPrefix(path, `\\`) {
		return true
	}

	if len(path) >= 3 && isASCIILetter(path[0]) && path[1] == ':' && (path[2] == '\\' || path[2] == '/') {
		return true
	}

	return false
}

func isASCIILetter(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
}
