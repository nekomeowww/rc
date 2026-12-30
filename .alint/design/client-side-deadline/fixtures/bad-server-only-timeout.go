package fixtures

import (
	"context"
	"net/http"
	"os/exec"
	"strconv"
	"time"
)

type ExecRequest struct {
	ContainerID    string
	Cmd            []string
	TimeoutSeconds int64
}

type ExecResponse struct {
	ExitCode int32
}

type RuntimeService interface {
	Exec(ctx context.Context, req *ExecRequest) (*ExecResponse, error)
}

type Runtime struct {
	service RuntimeService
	http    *http.Client
}

// Exec runs cmd in a container and asks the runtime to stop it after timeout.
func (r *Runtime) Exec(ctx context.Context, id string, cmd []string, timeout time.Duration) (int32, error) {
	resp, err := r.service.Exec(ctx, &ExecRequest{ // alint-expect: timeout is only sent as TimeoutSeconds; bound ctx with context.WithTimeout(ctx, timeout + grace)
		ContainerID:    id,
		Cmd:            cmd,
		TimeoutSeconds: int64(timeout / time.Second),
	})
	if err != nil {
		return 0, err
	}

	return resp.ExitCode, nil
}

// Wait runs a waiter process that gives up after timeout.
func Wait(ctx context.Context, timeout time.Duration) error {
	cmd := exec.CommandContext(ctx, "waiter", "--timeout="+strconv.Itoa(int(timeout.Seconds()))) // alint-expect: --timeout only bounds the child; bound ctx with context.WithTimeout
	return cmd.Run()
}
