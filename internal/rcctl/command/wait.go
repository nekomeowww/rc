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

package command

import (
	"context"
	"errors"
	"time"

	"k8s.io/apimachinery/pkg/util/wait"
)

// DefaultPollInterval is the standard polling cadence used by rcctl wait loops.
const DefaultPollInterval = 300 * time.Millisecond

// WaitUntil repeatedly calls check immediately and then every interval until
// check returns (true, nil), returns an error, or ctx is cancelled. A
// non-positive interval defaults to DefaultPollInterval.
func WaitUntil(ctx context.Context, interval time.Duration, check func(context.Context) (bool, error)) error {
	if check == nil {
		return errors.New("wait condition check is required")
	}

	if interval <= 0 {
		interval = DefaultPollInterval
	}

	return wait.PollUntilContextCancel(ctx, interval, true, check)
}
