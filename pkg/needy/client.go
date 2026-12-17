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

package needy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	needyv1 "github.com/nekomeowww/rc/apis/sdk/go/needy/v1"
	"github.com/nekomeowww/rc/pkg/needy/profile"
)

// RunSpec is what rc sends to create a run.
type RunSpec struct {
	// Name addresses the run in needy's CLI; rc keeps the returned ID.
	Name        string
	ProfileName string
	ProfileYAML string
	Args        []string
	Terminal    bool
	// WaitForRunner lets the create wait for the actor runner Pod to connect.
	WaitForRunner time.Duration
}

// Run is the part of needy's run record that rc publishes.
type Run struct {
	ID           string
	State        needyv1.RunState
	ActorState   needyv1.ActorState
	ExitCode     *int32
	Failure      string
	LastActivity time.Time
}

// IsTerminal reports whether the run has ended.
func (run Run) IsTerminal() bool {
	switch run.State {
	case needyv1.RunState_RUN_STATE_FINISHED, needyv1.RunState_RUN_STATE_STOPPED, needyv1.RunState_RUN_STATE_FAILED:
		return true
	default:
		return false
	}
}

// StateName returns the run's state name without the protobuf enum prefix.
func (run Run) StateName() string {
	return strings.TrimPrefix(run.State.String(), "RUN_STATE_")
}

// ActorStateName returns the actor's state name without the protobuf enum prefix.
func (run Run) ActorStateName() string {
	return strings.TrimPrefix(run.ActorState.String(), "ACTOR_STATE_")
}

// IsFailed reports whether the run ended in the failed state.
func (run Run) IsFailed() bool {
	return run.State == needyv1.RunState_RUN_STATE_FAILED
}

// IsStopped reports whether the run ended in the stopped state.
func (run Run) IsStopped() bool {
	return run.State == needyv1.RunState_RUN_STATE_STOPPED
}

// IsSucceeded reports whether the run terminated cleanly with exit code 0.
func (run Run) IsSucceeded() bool {
	return run.IsTerminal() && !run.IsFailed() && !run.IsStopped() && run.ExitCode != nil && *run.ExitCode == 0
}

// Daemon is the part of the needy daemon's API that the manager uses.
type Daemon interface {
	// CheckPlacement refuses a profile that would place any part on the
	// daemon's own Pod, or that needy finds invalid.
	CheckPlacement(ctx context.Context, profileYAML string) error
	// IsActorRunnerConnected reports whether a runner has connected and offers
	// Firecracker actors. needy learns a runner's capabilities only when it
	// connects, so placement is checked after that. A freshly minted runner
	// already reads as online, so the status alone does not tell.
	IsActorRunnerConnected(ctx context.Context, name string) (bool, error)
	// IsExecutorRunnerConnected requires an online runner advertising native execution.
	IsExecutorRunnerConnected(ctx context.Context, name string) (bool, error)
	MintRunnerCredential(ctx context.Context, name string, ttl time.Duration) (string, error)
	RevokeRunnerCredential(ctx context.Context, name string) error
	CreateRun(ctx context.Context, spec RunSpec) (Run, error)
	GetRun(ctx context.Context, id string) (Run, error)
	StopRun(ctx context.Context, id string, grace time.Duration) error
	Close() error
}

// Dialer connects to a daemon's control address (HOST:PORT) with a client
// token.
type Dialer interface {
	Dial(ctx context.Context, address, token string) (Daemon, error)
}

// ErrUnauthenticated means the daemon refused the client token, for example
// after it lost its state.
var ErrUnauthenticated = errors.New("needy daemon refused the client token")

// ErrPlacementUnavailable means runner placement is temporarily unavailable.
var ErrPlacementUnavailable = errors.New("needy placement is unavailable")

// ErrNotFound means the daemon has no such run or runner.
var ErrNotFound = errors.New("needy daemon has no such object")

// GRPCDialer dials a daemon over h2c. needy's listeners have no TLS; a
// NetworkPolicy or a mesh must protect the token in transit.
type GRPCDialer struct{}

// Dial implements Dialer.
func (GRPCDialer) Dial(_ context.Context, address, token string) (Daemon, error) {
	connection, err := grpc.NewClient("dns:///"+address,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithPerRPCCredentials(bearer(token)),
	)
	if err != nil {
		return nil, fmt.Errorf("dial needy daemon %s: %w", address, err)
	}

	return &grpcDaemon{
		connection: connection,
		runs:       needyv1.NewRunServiceClient(connection),
		runners:    needyv1.NewRunnerServiceClient(connection),
	}, nil
}

type bearer string

func (token bearer) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + string(token)}, nil
}

func (bearer) RequireTransportSecurity() bool {
	return false
}

type grpcDaemon struct {
	connection *grpc.ClientConn
	runs       needyv1.RunServiceClient
	runners    needyv1.RunnerServiceClient
}

func (daemon *grpcDaemon) CheckPlacement(ctx context.Context, profileYAML string) error {
	response, err := daemon.runs.CheckProfile(ctx, &needyv1.CheckProfileRequest{ProfileYaml: profileYAML})
	if err != nil {
		return classify(err)
	}

	var problems, warming []string

	for _, finding := range response.GetFindings() {
		if finding.GetSeverity() == needyv1.FindingSeverity_FINDING_SEVERITY_ERROR {
			// Source: https://github.com/needy-dev/needy/blob/v0.0.22/crates/daemon/src/schedule.rs#L115-L155
			// Runner registration and control connection can race CheckProfile.
			switch finding.GetDiagnostic().GetReason() {
			case "runner.not_found", "runner.not_connected", "runner.offline":
				warming = append(warming, finding.GetMessage())
			default:
				problems = append(problems, finding.GetMessage())
			}
		}
	}
	// An unresolved runner leaves the placement unset; an empty runner is the
	// daemon itself.
	if response.GetActor().GetRunner() == "" && (response.GetActor() != nil || len(warming) == 0) {
		problems = append(problems, "the actor is not placed on its actor runner")
	}

	var endpointExecutors map[string]struct{}

	decoded, decodeErr := profile.Decode([]byte(profileYAML))
	if decodeErr == nil {
		for name, executor := range decoded.Executors {
			if executor.Endpoint != nil && *executor.Endpoint != "" {
				if endpointExecutors == nil {
					endpointExecutors = make(map[string]struct{})
				}

				endpointExecutors[name] = struct{}{}
			}
		}
	}

	for name, placement := range response.GetExecutors() {
		if placement.GetRunner() == "" {
			if _, isEndpoint := endpointExecutors[name]; isEndpoint {
				continue
			}

			problems = append(problems, fmt.Sprintf("executor %s would run on the daemon", name))
		}
	}

	if len(problems) > 0 {
		return fmt.Errorf("profile cannot be placed: %s", strings.Join(problems, "; "))
	}

	if len(warming) > 0 {
		return fmt.Errorf("%w: %s", ErrPlacementUnavailable, strings.Join(warming, "; "))
	}

	return nil
}

func (daemon *grpcDaemon) IsActorRunnerConnected(ctx context.Context, name string) (bool, error) {
	response, err := daemon.runners.ListRunners(ctx, &needyv1.ListRunnersRequest{})
	if err != nil {
		return false, classify(err)
	}

	for _, runner := range response.GetRunners() {
		if runner.GetName() != name || runner.GetStatus() != needyv1.RunnerStatus_RUNNER_STATUS_ONLINE {
			continue
		}

		return slices.Contains(runner.GetCapabilities().GetActor(), needyv1.ActorDriver_ACTOR_DRIVER_LINUX_FIRECRACKER), nil
	}

	return false, nil
}

func (daemon *grpcDaemon) IsExecutorRunnerConnected(ctx context.Context, name string) (bool, error) {
	response, err := daemon.runners.ListRunners(ctx, &needyv1.ListRunnersRequest{})
	if err != nil {
		return false, classify(err)
	}

	for _, runner := range response.GetRunners() {
		if runner.GetName() != name || runner.GetStatus() != needyv1.RunnerStatus_RUNNER_STATUS_ONLINE {
			continue
		}

		return slices.Contains(runner.GetCapabilities().GetExecutor(), needyv1.ExecutorDriver_EXECUTOR_DRIVER_NATIVE), nil
	}

	return false, nil
}

func (daemon *grpcDaemon) MintRunnerCredential(ctx context.Context, name string, ttl time.Duration) (string, error) {
	response, err := daemon.runners.MintRunnerCredential(ctx, &needyv1.MintRunnerCredentialRequest{
		Name:  name,
		TtlMs: ttl.Milliseconds(),
		Roles: []needyv1.RunnerRole{needyv1.RunnerRole_RUNNER_ROLE_ACTOR},
	})
	if err != nil {
		return "", classify(err)
	}

	return response.GetCredential(), nil
}

func (daemon *grpcDaemon) RevokeRunnerCredential(ctx context.Context, name string) error {
	request := &needyv1.RevokeRunnerCredentialRequest{Name: name}

	_, err := daemon.runners.RevokeRunnerCredential(ctx, request)
	if err != nil {
		return classify(err)
	}

	return nil
}

func (daemon *grpcDaemon) CreateRun(ctx context.Context, spec RunSpec) (Run, error) {
	request := &needyv1.CreateRunRequest{
		ProfileYaml:     spec.ProfileYAML,
		ProfileName:     spec.ProfileName,
		Name:            spec.Name,
		ActorArgs:       spec.Args,
		WaitForRunnerMs: uint64(spec.WaitForRunner.Milliseconds()),
	}
	if spec.Terminal {
		request.Tty = &needyv1.WindowSize{
			Rows: 24,
			Cols: 80,
		}
	}

	response, err := daemon.runs.CreateRun(ctx, request)
	if err != nil {
		return Run{}, classify(err)
	}

	return runOf(response.GetRun()), nil
}

func (daemon *grpcDaemon) GetRun(ctx context.Context, id string) (Run, error) {
	response, err := daemon.runs.GetRun(ctx, &needyv1.GetRunRequest{RunId: id})
	if err != nil {
		return Run{}, classify(err)
	}

	return runOf(response.GetRun()), nil
}

func (daemon *grpcDaemon) StopRun(ctx context.Context, id string, grace time.Duration) error {
	graceMs := grace.Milliseconds()

	_, err := daemon.runs.StopRun(ctx, &needyv1.StopRunRequest{RunId: id, GraceMs: &graceMs})
	if err != nil {
		return classify(err)
	}

	return nil
}

func (daemon *grpcDaemon) Close() error {
	err := daemon.connection.Close()
	if err != nil {
		return fmt.Errorf("grpc connection: %w", err)
	}

	return nil
}

func runOf(run *needyv1.Run) Run {
	result := Run{
		ID:         run.GetRunId(),
		State:      run.GetState(),
		ActorState: run.GetActorState(),
		Failure:    run.GetFailure(),
	}

	if exit := run.GetActorExit(); exit != nil && exit.Code != nil {
		code := exit.GetCode()
		result.ExitCode = &code
	}

	if milliseconds := run.GetLastActivityMs(); milliseconds > 0 {
		result.LastActivity = time.UnixMilli(milliseconds)
	}

	return result
}

func classify(err error) error {
	switch status.Code(err) {
	case codes.Unavailable, codes.DeadlineExceeded:
		return fmt.Errorf("%w: %w", ErrPlacementUnavailable, err)
	case codes.Unauthenticated, codes.PermissionDenied:
		return fmt.Errorf("%w: %w", ErrUnauthenticated, err)
	case codes.NotFound:
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	default:
		return err
	}
}
