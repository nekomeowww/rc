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

package conditions

import (
	"errors"
	"time"
)

// BlockedError is why an object cannot reach one step of its desired state
// yet, for example a Workspace whose Worktree is not ready. Domain steps
// return it as an error so they can stop early; the controller phase that
// called them reports Reason and Message on its condition instead of failing
// the pass.
//
// A watch on the blocking object starts the next pass. RetryAfter is set only
// for a real deadline, such as a backoff after an admission rejection.
type BlockedError struct {
	Reason     string
	Message    string
	RetryAfter time.Duration
}

// Block returns a BlockedError that waits for a watch event. reason is any
// string type, so a typed reason constant needs no conversion.
func Block[R ~string](reason R, message string) *BlockedError {
	return &BlockedError{
		Reason:  string(reason),
		Message: message,
	}
}

// BlockFor returns a BlockedError that also waits for the deadline after. A
// non-positive after waits for a watch event only.
func BlockFor[R ~string](reason R, message string, after time.Duration) *BlockedError {
	return &BlockedError{
		Reason:     string(reason),
		Message:    message,
		RetryAfter: max(after, 0),
	}
}

// Error implements error.
func (b *BlockedError) Error() string {
	return b.Reason + ": " + b.Message
}

// AsBlockedError returns the BlockedError in err's chain.
func AsBlockedError(err error) (*BlockedError, bool) {
	return errors.AsType[*BlockedError](err)
}
