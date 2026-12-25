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

package supervisor

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	processwire "github.com/nekomeowww/rc/internal/common/process"
)

// Client talks to one rc-kube local endpoint.
type Client struct {
	socketPath string
}

// NewClient creates a local protocol client.
func NewClient(socketPath string) *Client {
	return &Client{socketPath: socketPath}
}

func (client *Client) Start(ctx context.Context, request processwire.StartRequest) (processwire.State, error) {
	return client.stateRequest(ctx, protocolRequest{Action: "start", Start: &request})
}

func (client *Client) Inspect(ctx context.Context, id string) (processwire.State, error) {
	return client.stateRequest(ctx, protocolRequest{Action: "inspect", ID: id})
}

func (client *Client) Stop(ctx context.Context, id string) (processwire.State, error) {
	return client.stateRequest(ctx, protocolRequest{Action: "stop", ID: id})
}

// PruneHistory applies a retention policy to finished process records.
func (client *Client) PruneHistory(ctx context.Context, policy processwire.HistoryPolicy) error {
	_, err := client.stateRequest(ctx, protocolRequest{Action: "prune-history", History: &policy})
	return err
}

// Touch reports work happening inside the runtime, so idle suspension waits.
func (client *Client) Touch(ctx context.Context) error {
	_, err := client.stateRequest(ctx, protocolRequest{Action: "touch"})
	return err
}

// LastActivity returns the last activity the supervisor recorded, or the zero
// time when it recorded none.
func (client *Client) LastActivity(ctx context.Context) (time.Time, error) {
	connection, _, response, err := client.open(ctx, protocolRequest{Action: "activity"})
	if err != nil {
		return time.Time{}, err
	}

	defer func() { _ = connection.Close() }()

	err = responseError(response)
	if err != nil {
		return time.Time{}, err
	}

	if response.LastActivity == nil {
		return time.Time{}, nil
	}

	return *response.LastActivity, nil
}

// Modules returns the Module table of the rc-kube serving the endpoint.
func (client *Client) Modules(ctx context.Context) (podmanifest.ModuleReport, error) {
	connection, _, response, err := client.open(ctx, protocolRequest{Action: protocolActionModules})
	if err != nil {
		return podmanifest.ModuleReport{}, err
	}

	defer func() { _ = connection.Close() }()

	err = responseError(response)
	if err != nil {
		return podmanifest.ModuleReport{}, err
	}

	if response.Modules == nil {
		return podmanifest.ModuleReport{}, errors.New("rc-kube answered the modules action without a Module table")
	}

	return *response.Modules, nil
}

// List returns every process the supervisor has recorded, newest first.
func (client *Client) List(ctx context.Context) ([]processwire.HistoryEntry, error) {
	connection, _, response, err := client.open(ctx, protocolRequest{Action: "list"})
	if err != nil {
		return nil, err
	}

	defer func() { _ = connection.Close() }()

	err = responseError(response)
	if err != nil {
		return nil, err
	}

	return response.Entries, nil
}

func (client *Client) Resize(ctx context.Context, id string, clientID string, rows uint16, columns uint16) error {
	_, err := client.stateRequest(ctx, protocolRequest{Action: "resize", ID: id, ClientID: clientID, Rows: rows, Columns: columns})
	return err
}

func (client *Client) Logs(ctx context.Context, id string, output io.Writer) error {
	connection, reader, response, err := client.open(ctx, protocolRequest{Action: "logs", ID: id})
	if err != nil {
		return err
	}

	defer func() { _ = connection.Close() }()

	err = responseError(response)
	if err != nil {
		return err
	}

	_, err = io.Copy(output, reader)
	if err != nil {
		return fmt.Errorf("copy: %w", err)
	}

	if response.State.TranscriptTruncated {
		return processwire.ErrTranscriptTruncated
	}

	return nil
}

// Attach streams process output to output and forwards input. With
// CloseInputOnEOF, input travels as frames and its end closes the process's
// standard input after every byte before it, while output keeps streaming.
func (client *Client) Attach(ctx context.Context, id string, clientID string, input io.Reader, output io.Writer, options processwire.AttachOptions) error {
	connection, reader, response, err := client.open(ctx, protocolRequest{
		Action:          "attach",
		ID:              id,
		ClientID:        clientID,
		Rows:            options.Rows,
		Columns:         options.Columns,
		Lossless:        options.Lossless,
		CloseInputOnEOF: options.CloseInputOnEOF,
	})
	if err != nil {
		return err
	}

	defer func() { _ = connection.Close() }()

	err = responseError(response)
	if err != nil {
		return err
	}

	if input != nil {
		go func() {
			if options.CloseInputOnEOF {
				_ = writeInputFrames(connection, input)
				return
			}

			_, _ = io.Copy(connection, input)
		}()
	}

	_, err = io.Copy(output, reader)

	if ctx.Err() != nil {
		wrapErr := ctx.Err()
		if wrapErr != nil {
			return fmt.Errorf("err: %w", wrapErr)
		}

		return nil
	}

	if err == nil && response.State.TranscriptTruncated {
		// The replay of output produced before this client attached stopped
		// at the transcript limit; everything after it arrived.
		return processwire.ErrTranscriptTruncated
	}

	if err != nil {
		return fmt.Errorf("copy: %w", err)
	}

	return nil
}

// Ping verifies that initialization finished and the supervisor accepts requests.
func (client *Client) Ping(ctx context.Context) error {
	_, err := client.stateRequest(ctx, protocolRequest{Action: protocolActionPing})
	return err
}

// Diagnostics returns managed service statuses and cgroup OOM telemetry from
// the local supervisor.
func (client *Client) Diagnostics(ctx context.Context) (Diagnostics, error) {
	connection, _, response, err := client.open(ctx, protocolRequest{Action: "diagnostics"})
	if err != nil {
		return Diagnostics{}, err
	}

	defer func() { _ = connection.Close() }()

	err = responseError(response)
	if err != nil {
		return Diagnostics{}, err
	}

	if response.Diagnostics == nil {
		return Diagnostics{}, nil
	}

	return *response.Diagnostics, nil
}

func (client *Client) stateRequest(ctx context.Context, request protocolRequest) (processwire.State, error) {
	connection, _, response, err := client.open(ctx, request)
	if err != nil {
		return processwire.State{}, err
	}

	defer func() { _ = connection.Close() }()

	err = responseError(response)
	if err != nil {
		return processwire.State{}, err
	}

	return response.State, nil
}

func (client *Client) open(ctx context.Context, request protocolRequest) (net.Conn, *bufio.Reader, protocolResponse, error) {
	connection, err := dialLocal(ctx, client.socketPath)
	if err != nil {
		return nil, nil, protocolResponse{}, fmt.Errorf("connect to rc-kube: %w", err)
	}

	connection = bindConnectionContext(ctx, connection)
	request.Version = protocolVersion

	data, err := json.Marshal(request)
	if err != nil {
		_ = connection.Close()
		return nil, nil, protocolResponse{}, fmt.Errorf("encode rc-kube request: %w", err)
	}

	_, err = connection.Write(append(data, '\n'))
	if err != nil {
		_ = connection.Close()
		return nil, nil, protocolResponse{}, fmt.Errorf("write rc-kube request: %w", err)
	}

	reader := bufio.NewReader(connection)

	line, err := reader.ReadBytes('\n')
	if err != nil {
		_ = connection.Close()
		return nil, nil, protocolResponse{}, fmt.Errorf("read rc-kube response: %w", err)
	}

	response := protocolResponse{}

	err = json.Unmarshal(line, &response)
	if err != nil {
		_ = connection.Close()
		return nil, nil, protocolResponse{}, fmt.Errorf("decode rc-kube response: %w", err)
	}

	if response.Version != protocolVersion {
		_ = connection.Close()
		return nil, nil, protocolResponse{}, fmt.Errorf("rc-kube protocol version %d is not supported", response.Version)
	}

	return connection, reader, response, nil
}

func responseError(response protocolResponse) error {
	if response.Error == "" {
		return nil
	}

	switch response.Code {
	case "not_found":
		return fmt.Errorf("%w: %s", processwire.ErrNotFound, response.Error)
	case "conflict":
		return fmt.Errorf("%w: %s", ErrProcessConflict, response.Error)
	default:
		return errors.New(response.Error)
	}
}
