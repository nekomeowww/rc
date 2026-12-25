//go:build !windows

package supervisor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
)

func listenLocal(address string) (net.Listener, error) {
	err := os.MkdirAll(filepath.Dir(address), 0o700)
	if err != nil {
		return nil, fmt.Errorf("mkdir all: %w", err)
	}

	err = os.Remove(address)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("remove: %w", err)
	}

	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", address)
	if err != nil {
		return nil, fmt.Errorf("listen: %w", err)
	}

	err = os.Chmod(address, 0o600)
	if err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("chmod: %w", err)
	}

	return listener, nil
}

func dialLocal(ctx context.Context, address string) (net.Conn, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", address)
	if err != nil {
		return nil, fmt.Errorf("dial unix socket: %w", err)
	}

	return conn, nil
}
