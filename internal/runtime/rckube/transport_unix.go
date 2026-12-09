//go:build !windows

package rckube

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
)

func listenLocal(address string) (net.Listener, error) {
	err := os.MkdirAll(filepath.Dir(address), 0o700)
	if err != nil {
		return nil, err
	}

	err = os.Remove(address)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", address)
	if err != nil {
		return nil, err
	}

	err = os.Chmod(address, 0o600)
	if err != nil {
		_ = listener.Close()
		return nil, err
	}

	return listener, nil
}

func dialLocal(ctx context.Context, address string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", address)
}
