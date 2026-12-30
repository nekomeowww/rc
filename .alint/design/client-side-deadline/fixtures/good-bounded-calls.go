package fixtures

import (
	"context"
	"time"
)

type StatusRequest struct {
	ID string
}

type SessionRequest struct {
	Role            string
	DurationSeconds int64
}

type Service interface {
	Status(ctx context.Context, req *StatusRequest) error
	Mint(ctx context.Context, req *SessionRequest) error
	Exec(ctx context.Context, id string, timeout time.Duration) error
}

const execGrace = 5 * time.Second

type Client struct {
	service Service
}

// Exec bounds its own side of the call and lets the server time out first.
func (c *Client) Exec(ctx context.Context, id string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout+execGrace)
	defer cancel()

	return c.service.Exec(ctx, id, timeout)
}

// Revalidate passes the timeout to a wrapper that bounds the call itself.
func (c *Client) Revalidate(ctx context.Context, id string) error {
	return c.Exec(ctx, id, 10*time.Second)
}

// Mint asks for credentials that live for lifetime; it is not a call timeout.
func (c *Client) Mint(ctx context.Context, role string, lifetime time.Duration) error {
	return c.service.Mint(ctx, &SessionRequest{
		Role:            role,
		DurationSeconds: int64(lifetime / time.Second),
	})
}
