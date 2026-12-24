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

package needy_test

import (
	"bytes"
	"context"
	"io"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/needy"
)

func TestActorBridgeDialScriptRetriesUntilListenerBinds(t *testing.T) {
	t.Parallel()

	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available in PATH")
	}

	// Reserve a free loopback port, then close it so initial dial attempts fail
	// with ECONNREFUSED until the delayed listener binds.
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	addr := probe.Addr().(*net.TCPAddr)
	require.NoError(t, probe.Close())

	// Allow headroom above needy.BridgeDialScript's 15s internal retry deadline:
	// on loaded Windows CI runners, node cold-start plus TCP loopback SYN
	// retransmission before ECONNREFUSED can exceed 10s.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, nodeBin, "-e", needy.BridgeDialScript, "127.0.0.1", strconv.Itoa(addr.Port))
	cmd.Stdin = strings.NewReader("hello bridge\n")

	var stdout, stderr bytes.Buffer

	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	require.NoError(t, cmd.Start())

	// Start the TCP listener 300ms after the dial script begins so the script
	// must survive at least one ECONNREFUSED retry.
	time.Sleep(300 * time.Millisecond)

	listener, err := net.Listen("tcp", addr.String())
	require.NoError(t, err)

	defer func() {
		_ = listener.Close()
	}()

	serverErr := make(chan error, 1)

	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			serverErr <- acceptErr
			return
		}

		defer func() {
			_ = conn.Close()
		}()

		received, readErr := io.ReadAll(conn)
		if readErr != nil {
			serverErr <- readErr
			return
		}

		_, writeErr := conn.Write(append([]byte("ack: "), received...))
		serverErr <- writeErr
	}()

	require.NoError(t, cmd.Wait(), "stderr: %s", stderr.String())
	require.NoError(t, <-serverErr)
	assert.Equal(t, "ack: hello bridge\n", stdout.String())
}
