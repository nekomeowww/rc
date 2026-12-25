package supervisor

import (
	"context"
	"fmt"
	"net"
)

// contextConnection binds cancellation to the entire connection lifetime,
// including response and stream reads after DialContext has completed.
type contextConnection struct {
	net.Conn

	ctx  context.Context
	stop func() bool
}

func bindConnectionContext(ctx context.Context, connection net.Conn) net.Conn {
	return &contextConnection{
		Conn: connection, ctx: ctx,
		stop: context.AfterFunc(ctx, func() { _ = connection.Close() }),
	}
}

func (connection *contextConnection) Read(data []byte) (int, error) {
	n, err := connection.Conn.Read(data)
	if err != nil && connection.ctx.Err() != nil {
		return n, connection.ctx.Err() //nolint:wrapcheck // preserve context cancellation error on net.Conn
	}

	return n, err //nolint:wrapcheck // io.Reader contract requires returning bare io.EOF on net.Conn.
}

func (connection *contextConnection) Write(data []byte) (int, error) {
	n, err := connection.Conn.Write(data)
	if err != nil && connection.ctx.Err() != nil {
		return n, connection.ctx.Err() //nolint:wrapcheck // preserve context cancellation error on net.Conn
	}

	return n, err //nolint:wrapcheck // net.Conn.Write must preserve underlying transport errors.
}

func (connection *contextConnection) Close() error {
	connection.stop()

	wrapErr := connection.Conn.Close()
	if wrapErr != nil {
		return fmt.Errorf("close: %w", wrapErr)
	}

	return nil
}
