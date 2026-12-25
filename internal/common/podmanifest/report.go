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

package podmanifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// ModuleState is where a Module is in its life in one container run.
type ModuleState string

const (
	// ModuleDisabled: the Module does not run in this container. Its Probe
	// does not run.
	ModuleDisabled ModuleState = "Disabled"
	// ModuleUnavailable: the Module cannot run here. Terminal for this
	// container run.
	ModuleUnavailable ModuleState = "Unavailable"
	// ModuleStarting: the Probe passed; Start or Ready is running.
	ModuleStarting ModuleState = "Starting"
	// ModuleRunning: Ready returned.
	ModuleRunning ModuleState = "Running"
	// ModuleFailed: the Module was meant to run and broke.
	ModuleFailed ModuleState = "Failed"
)

// ModuleReason explains a Disabled, Unavailable, or Failed Module. The set is
// closed.
type ModuleReason string

const (
	// ReasonNotInManifest: the Pod Manifest does not turn the Module on.
	ReasonNotInManifest ModuleReason = "NotInManifest"
	// ReasonNotConfigured: a core Module whose settings are absent, for
	// example the initialize-actions Module of a Pod without actions.
	ReasonNotConfigured ModuleReason = "NotConfigured"

	// ReasonCapabilityMissing: the Probe found that the host does not provide
	// what the RuntimeDefinition claims.
	ReasonCapabilityMissing ModuleReason = "CapabilityMissing"
	// ReasonDependencyUnavailable: a Module this one requires is not
	// Running.
	ReasonDependencyUnavailable ModuleReason = "DependencyUnavailable"
	// ReasonUnsupportedOS: the Module has no meaning on this operating
	// system.
	ReasonUnsupportedOS ModuleReason = "UnsupportedOS"

	// ReasonStartFailed: building, probing, starting, or readying the Module
	// returned an error.
	ReasonStartFailed ModuleReason = "StartFailed"
	// ReasonStartTimeout: Start or Ready did not return in time.
	ReasonStartTimeout ModuleReason = "StartTimeout"
	// ReasonExited: Serve returned before the container stopped.
	ReasonExited ModuleReason = "Exited"
)

// ModuleStatus is one row of the Module table.
type ModuleStatus struct {
	Name      string       `json:"name"`
	Container string       `json:"container"`
	Required  bool         `json:"required"`
	State     ModuleState  `json:"state"`
	Reason    ModuleReason `json:"reason,omitempty"`
	Message   string       `json:"message,omitempty"`
	// Since is when the Module entered State.
	Since time.Time `json:"since"`
}

// ModuleReport is the Module table of one container run.
type ModuleReport struct {
	// Fingerprint is the Pod Manifest fingerprint the container runs.
	Fingerprint string `json:"fingerprint,omitempty"`
	// Cause names the required Module whose Probe or Start failure ended the
	// container run. It is empty while the run goes on, and after a clean
	// shutdown.
	Cause   string         `json:"cause,omitempty"`
	Modules []ModuleStatus `json:"modules"`
}

// TerminationMessageLimit is the most bytes the kubelet keeps of one
// container's termination message.
//
// Source: https://github.com/kubernetes/api/blob/v0.37.4/core/v1/types.go
// (Container.TerminationMessagePath: "Will be truncated by the node if
// greater than 4096 bytes").
const TerminationMessageLimit = 4096

// TerminationMessagePath is the kubelet's default terminationMessagePath,
// where rc-kube writes the Module table.
//
// Source: https://github.com/kubernetes/api/blob/v0.37.4/core/v1/types.go
// (TerminationMessagePathDefault).
const TerminationMessagePath = "/dev/termination-log"

// terminationVersion is the "v" field of the compact termination form.
const terminationVersion = 1

// terminationMessage is the compact form of a ModuleReport. Each row is
// [name, state, reason, message], with empty trailing elements left out.
type terminationMessage struct {
	V           int        `json:"v"`
	Fingerprint string     `json:"fp,omitempty"`
	Cause       string     `json:"cause,omitempty"`
	Truncated   bool       `json:"trunc,omitempty"`
	Modules     [][]string `json:"modules"`
}

// EncodeTerminationMessage returns the compact JSON form of r that rc-kube
// writes to the termination message file. The result is at most
// TerminationMessageLimit bytes: it trims messages first, then drops Disabled
// and Running rows, and only then drops other rows, keeping the Cause row.
func (r *ModuleReport) EncodeTerminationMessage() []byte {
	for _, maxMessage := range []int{256, 96, 32, 0} {
		data := r.encodeCompact(maxMessage, nil)
		if len(data) <= TerminationMessageLimit {
			return data
		}
	}

	keep := func(status ModuleStatus) bool {
		return status.Name == r.Cause || (status.State != ModuleDisabled && status.State != ModuleRunning)
	}

	kept := slices.DeleteFunc(slices.Clone(r.Modules), func(status ModuleStatus) bool { return !keep(status) })
	for len(kept) > 0 {
		data := r.encodeCompact(0, kept)
		if len(data) <= TerminationMessageLimit {
			return data
		}

		// Drop the last row that is not the Cause.
		last := -1
		for i, status := range slices.Backward(kept) {
			if status.Name != r.Cause {
				last = i
				break
			}
		}

		if last < 0 {
			break
		}

		kept = slices.Delete(kept, last, last+1)
	}

	return r.encodeCompact(0, make([]ModuleStatus, 0))
}

// encodeCompact renders r with messages cut to maxMessage bytes. A non-nil
// rows replaces r.Modules and marks the result truncated.
func (r *ModuleReport) encodeCompact(maxMessage int, rows []ModuleStatus) []byte {
	message := terminationMessage{
		V:           terminationVersion,
		Fingerprint: r.Fingerprint,
		Cause:       r.Cause,
		Truncated:   rows != nil,
	}

	source := r.Modules
	if rows != nil {
		source = rows
	}

	message.Modules = make([][]string, 0, len(source))
	for _, status := range source {
		row := []string{status.Name, string(status.State), string(status.Reason), truncateUTF8(status.Message, maxMessage)}
		for len(row) > 2 && row[len(row)-1] == "" {
			row = row[:len(row)-1]
		}

		message.Modules = append(message.Modules, row)
	}

	data, err := json.Marshal(message)
	if err != nil {
		// Strings and ints only; Marshal cannot fail.
		panic(fmt.Sprintf("marshal termination message: %v", err))
	}

	return data
}

// truncateUTF8 cuts s to at most limit bytes on a rune boundary.
func truncateUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}

	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}

	return s[:cut]
}

// ErrNotModuleReport means a termination message does not hold a Module
// table, for example because the kubelet fell back to the container log.
var ErrNotModuleReport = errors.New("termination message is not a Module report")

// DecodeTerminationMessage parses the compact form EncodeTerminationMessage
// writes. Container, Required, and Since are not part of the compact form
// and stay zero.
func DecodeTerminationMessage(data string) (*ModuleReport, error) {
	if !strings.HasPrefix(strings.TrimSpace(data), `{"v":`) {
		return nil, ErrNotModuleReport
	}

	var message terminationMessage

	err := json.Unmarshal([]byte(data), &message)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotModuleReport, err)
	}

	if message.V != terminationVersion {
		return nil, fmt.Errorf("%w: version %d", ErrNotModuleReport, message.V)
	}

	report := &ModuleReport{
		Fingerprint: message.Fingerprint,
		Cause:       message.Cause,
		Modules:     make([]ModuleStatus, 0, len(message.Modules)),
	}

	for _, row := range message.Modules {
		if len(row) < 2 {
			return nil, fmt.Errorf("%w: row %v has no state", ErrNotModuleReport, row)
		}

		status := ModuleStatus{Name: row[0], State: ModuleState(row[1])}
		if len(row) > 2 {
			status.Reason = ModuleReason(row[2])
		}

		if len(row) > 3 {
			status.Message = row[3]
		}

		report.Modules = append(report.Modules, status)
	}

	return report, nil
}

// causeMessageLimit bounds the Module message in one DescribeTermination
// line.
const causeMessageLimit = 256

// DescribeTermination renders the termination message of a container that
// exited with exitCode as one line for a status condition. rc-kube writes its
// Module table there: a non-zero exit with a cause becomes one line naming
// the required Module that ended the run, and any other table says nothing
// worth keeping, so it renders "". The second result is false when message is
// not a Module table; the caller keeps such a message as it is.
func DescribeTermination(exitCode int32, message string) (string, bool) {
	report, err := DecodeTerminationMessage(message)
	if err != nil {
		return "", false
	}

	if exitCode == 0 || report.Cause == "" {
		return "", true
	}

	i := slices.IndexFunc(report.Modules, func(status ModuleStatus) bool { return status.Name == report.Cause })
	if i < 0 {
		return "Module " + report.Cause + " ended the run", true
	}

	cause := report.Modules[i]

	line := fmt.Sprintf("Module %s is %s (%s)", cause.Name, cause.State, cause.Reason)
	if cause.Message == "" {
		return line, true
	}

	runes := []rune(cause.Message)
	if len(runes) > causeMessageLimit {
		runes = append(runes[:causeMessageLimit-3], []rune("...")...)
	}

	return line + ": " + string(runes), true
}
