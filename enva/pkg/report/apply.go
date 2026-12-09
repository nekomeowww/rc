package report

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
)

// maxApplyResultRecordBytes bounds one line of a build Pod's log that
// ReadApplyResultRecord reads.
const maxApplyResultRecordBytes = 4 << 20

// Activation is how a shell activates an environment that was replayed. It
// is derived from what was installed, never written in the EnvSpec.
type Activation struct {
	// PathPrepend lists the directories to put before PATH, in order.
	PathPrepend []string `json:"pathPrepend,omitempty"`
	// Env holds the variables to set.
	Env map[string]string `json:"env,omitempty"`
	// ShellHooks lists the scripts a shell sources, in order.
	ShellHooks []string `json:"shellHooks,omitempty"`
}

// IsZero reports whether a carries no activation entries.
func (a Activation) IsZero() bool {
	return len(a.PathPrepend) == 0 && len(a.Env) == 0 && len(a.ShellHooks) == 0
}

// ApplyFailureReason classifies an apply failure across process boundaries
// without parsing error strings.
type ApplyFailureReason string

const (
	// ApplyFailureReasonEmptyPrefix reports that a replay left the directory
	// of a Prefix environment empty.
	ApplyFailureReasonEmptyPrefix ApplyFailureReason = "EmptyPrefix"
)

// ApplyResult is the structured summary of an apply run, written to a
// termination log or result record.
type ApplyResult struct {
	Steps         []BuildStepSummary `json:"steps,omitempty"`
	FailedStep    *FailedStep        `json:"failedStep,omitempty"`
	Activation    Activation         `json:"activation"`
	FailureReason ApplyFailureReason `json:"failureReason,omitempty"`
	Error         string             `json:"error,omitempty"`
	Cancelled     bool               `json:"cancelled,omitempty"`
}

// ApplyTerminationLog is what `rc-kube env apply --termination-log` writes to
// the termination log of a build Pod: the ApplyResult trimmed to the 4 KiB a
// termination log holds. When the activation alone would not fit, it is left
// out and ActivationInLog is set: the full result is then the
// ApplyResultRecord that ends the container's log.
type ApplyTerminationLog struct {
	ApplyResult

	// ActivationInLog reports that Activation was left out because it did not
	// fit, and that the ApplyResultRecord at the end of the log carries it.
	ActivationInLog bool `json:"activationInLog,omitempty"`
}

// ApplyResultRecord is the last line that `rc-kube env apply
// --termination-log` prints: the whole ApplyResult, which no termination log
// could hold when its activation is large, such as the variables of CUDA
// packages in a pixi environment.
type ApplyResultRecord struct {
	ApplyResult *ApplyResult `json:"applyResult"`
}

// EncodeApplyTerminationLog marshals res into compact JSON guaranteed to fit
// within MaxTerminationLogBytes (4096 bytes) as an ApplyTerminationLog. An
// activation is never trimmed: when it does not fit, or the replay failed and
// nothing activates the result, it is left out with ActivationInLog set, and
// the ApplyResultRecord that ends the output carries it.
func EncodeApplyTerminationLog(res ApplyResult) ([]byte, error) {
	return encodeApplyTerminationLogWithLimit(res, MaxTerminationLogBytes)
}

func encodeApplyTerminationLogWithLimit(res ApplyResult, limit int) ([]byte, error) {
	out := cloneApplyResult(res)
	if len(out.Steps) > MaxBuildResultSteps {
		out.Steps = out.Steps[len(out.Steps)-MaxBuildResultSteps:]
	}

	log := ApplyTerminationLog{ApplyResult: out}
	failed := log.Error != "" || log.FailedStep != nil

	moveActivation := func() bool {
		if log.ActivationInLog || log.Activation.IsZero() {
			return false
		}

		log.Activation = Activation{}
		log.ActivationInLog = true

		return true
	}

	if failed {
		// The controller reads the error of a failed replay, not what it
		// would have activated, so the error keeps the room.
		moveActivation()
	}

	marshal := func() ([]byte, error) {
		data, err := json.Marshal(log)
		if err != nil {
			return nil, fmt.Errorf("encode apply result: %w", err)
		}

		return data, nil
	}

	data, err := fitTerminationLog(
		limit,
		marshal,
		func(int) bool {
			if failed {
				return false
			}

			return trimOldestStep(&log.Steps, nil, 1)
		},
		func(int) bool {
			return moveActivation()
		},
		func(excess int) bool {
			if log.FailedStep == nil {
				return false
			}

			return trimLogTail(&log.FailedStep.LogTail, excess)
		},
		func(int) bool {
			return trimOldestStep(&log.Steps, nil, 0)
		},
		func(excess int) bool {
			if log.Error == "" {
				return false
			}

			log.Error = log.Error[:max(0, len(log.Error)-excess)]

			return true
		},
	)
	if err != nil {
		return nil, err
	}

	if len(data) > limit {
		return nil, fmt.Errorf(
			"apply result is %d bytes after trimming, more than the %d bytes of a termination log",
			len(data),
			limit,
		)
	}

	return data, nil
}

// WriteApplyTerminationLog encodes res to <= 4 KiB JSON and writes it to path.
// The kubelet bind-mounts the file, so it is written in place.
func WriteApplyTerminationLog(path string, res ApplyResult) error {
	data, err := EncodeApplyTerminationLog(res)
	if err != nil {
		return err
	}

	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write termination log: %w", err)
	}

	return nil
}

// WriteApplyResultRecord prints res as the ApplyResultRecord line that ends
// the output of a build Pod.
func WriteApplyResultRecord(w io.Writer, res ApplyResult) error {
	data, err := json.Marshal(ApplyResultRecord{ApplyResult: &res})
	if err != nil {
		return fmt.Errorf("encode apply result: %w", err)
	}

	if _, err := fmt.Fprintf(w, "%s\n", data); err != nil {
		return fmt.Errorf("print apply result: %w", err)
	}

	return nil
}

// ReadApplyResultRecord returns the result of the last ApplyResultRecord in
// log, the end of a build Pod's apply container log. Other lines, such as
// progress events and step output, are skipped.
func ReadApplyResultRecord(log io.Reader) (*ApplyResult, error) {
	scanner := bufio.NewScanner(log)
	scanner.Buffer(make([]byte, 0, 64<<10), maxApplyResultRecordBytes)

	var result *ApplyResult

	for scanner.Scan() {
		var record ApplyResultRecord
		if json.Unmarshal(scanner.Bytes(), &record) == nil && record.ApplyResult != nil {
			result = record.ApplyResult
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read the apply result from the log: %w", err)
	}

	if result == nil {
		return nil, errors.New("the log has no apply result")
	}

	return result, nil
}

func cloneApplyResult(res ApplyResult) ApplyResult {
	out := res
	if len(res.Steps) > 0 {
		out.Steps = slices.Clone(res.Steps)
	}

	if res.FailedStep != nil {
		fsCopy := *res.FailedStep
		out.FailedStep = &fsCopy
	}

	if len(res.Activation.PathPrepend) > 0 {
		out.Activation.PathPrepend = slices.Clone(res.Activation.PathPrepend)
	}

	if len(res.Activation.Env) > 0 {
		out.Activation.Env = maps.Clone(res.Activation.Env)
	}

	if len(res.Activation.ShellHooks) > 0 {
		out.Activation.ShellHooks = slices.Clone(res.Activation.ShellHooks)
	}

	return out
}
