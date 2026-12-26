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

// Package netx holds listener helpers shared by rc's network servers.
package netx

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/failsafe-go/failsafe-go"
	"github.com/failsafe-go/failsafe-go/retrypolicy"
)

// Reference: https://github.com/golang/go/blob/go1.27.5/src/net/http/server.go#L3574-L3605
// NOTICE: the same delays as net/http.Server.Serve, which retries a failed
// Accept after 5ms, doubling up to 1s. net/http retries only a Temporary
// net.Error and returns any other; rc servers retry every error but a
// closed listener, because a gateway or sidecar that returns stops serving
// for good.
const (
	minAcceptRetry = 5 * time.Millisecond
	maxAcceptRetry = time.Second
)

// Accept returns the next connection of ln. It retries a failed Accept with
// a delay that starts at 5ms and doubles up to 1s, and calls onRetry, when
// it is not nil, with each error and the delay before the next try. It
// returns net.ErrClosed once ln is closed, and the context error once ctx
// ends, including during a delay.
func Accept(ctx context.Context, ln net.Listener, onRetry func(err error, retryIn time.Duration)) (net.Conn, error) {
	policy := retrypolicy.NewBuilder[net.Conn]().
		WithMaxRetries(-1).
		WithBackoff(minAcceptRetry, maxAcceptRetry).
		AbortOnErrors(net.ErrClosed).
		OnRetryScheduled(func(event failsafe.ExecutionScheduledEvent[net.Conn]) {
			if onRetry != nil {
				onRetry(event.LastError(), event.Delay)
			}
		}).
		Build()

	conn, err := failsafe.With[net.Conn](policy).WithContext(ctx).Get(ln.Accept)
	if err != nil {
		return nil, fmt.Errorf("accept connection: %w", err)
	}

	return conn, nil
}
