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

package datadssh

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	charmssh "charm.land/ssh"
	"github.com/sourcegraph/conc/panics"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	gossh "golang.org/x/crypto/ssh"

	"github.com/nekomeowww/rc/internal/datad/sandbox"
	"github.com/nekomeowww/rc/internal/runtime/rckube"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
	"github.com/nekomeowww/rc/pkg/sshproto"
)

type sessionContextKey int

const (
	ctxKeyPTYReq sessionContextKey = iota + 1
	ctxKeyWinCh
)

const (
	defaultHandshakeTimeout = 15 * time.Second
	envTerm                 = "TERM"
	osWindows               = "windows"
)

// Config configures the in-Pod mTLS SSH Data Plane server.
type Config struct {
	ListenAddr            string
	SPIFFESource          providerspiffe.X509Source
	AllowedClientSPIFFEID spiffeid.ID
	// Insecure disables mTLS. Intended only for local tests or already-authenticated transports.
	Insecure         bool
	HomeDir          string
	WorkspaceDir     string
	HandshakeTimeout time.Duration
}

// Server serves SSH (shell, exec, PTY, SFTP, direct-tcpip) inside rc-kube over
// mTLS, backed by charm.land/ssh and rckube.Supervisor.
type Server struct {
	supervisor *rckube.Supervisor
	env        sandbox.RuntimeEnv
}

// NewServer creates an in-Pod SSH Data Plane server bound to supervisor.
func NewServer(supervisor *rckube.Supervisor, homeDir, workspaceDir string) *Server {
	return &Server{
		supervisor: supervisor,
		env:        sandbox.NewRuntimeEnv(supervisor, homeDir, workspaceDir),
	}
}

// Serve binds cfg.ListenAddr and serves SSH connections until ctx is cancelled.
func (s *Server) Serve(ctx context.Context, cfg Config) error {
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = (&net.TCPAddr{Port: sshproto.DefaultPort}).String()
	}

	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("listen on ssh address %s: %w", cfg.ListenAddr, err)
	}

	return s.ServeListener(ctx, listener, cfg)
}

// ServeListener serves SSH connections on an already-bound listener until ctx is cancelled.
func (s *Server) ServeListener(ctx context.Context, listener net.Listener, cfg Config) error {
	hostSigner, err := sshproto.GenerateEd25519Signer()
	if err != nil {
		_ = listener.Close()
		return err
	}

	wrappedListener, err := sandbox.WrapListener(listener, sandbox.TLSConfig{
		SPIFFESource:          cfg.SPIFFESource,
		AllowedClientSPIFFEID: cfg.AllowedClientSPIFFEID,
		Insecure:              cfg.Insecure,
		NextProtos:            []string{sshproto.ProtocolALPN},
	})
	if err != nil {
		_ = listener.Close()
		return err
	}

	listener = wrappedListener

	handshakeTimeout := cfg.HandshakeTimeout
	if handshakeTimeout <= 0 {
		handshakeTimeout = defaultHandshakeTimeout
	}

	var (
		sessionMu      sync.Mutex
		sessionClosing bool
		sessionWG      sync.WaitGroup
	)

	runTrackedSession := func(sess charmssh.Session, fn func(charmssh.Session)) {
		sessionMu.Lock()
		if sessionClosing {
			sessionMu.Unlock()

			_ = sess.Exit(1)

			return
		}

		sessionWG.Add(1)
		sessionMu.Unlock()

		defer sessionWG.Done()

		var catcher panics.Catcher
		catcher.Try(func() {
			fn(sess)
		})

		if catcher.Recovered() != nil {
			_ = sess.Exit(1)
		}
	}

	// Inner SSH connections arrive exclusively over the mTLS channel verified by
	// pki.ReloadingServerTLSConfigWithALPN (unless Insecure is set), so client
	// SSH authentication handlers are intentionally left nil.
	srv := &charmssh.Server{
		Version:          "rc-datad",
		HandshakeTimeout: handshakeTimeout,
		Handler: func(sess charmssh.Session) {
			runTrackedSession(sess, s.handleSession)
		},
		PtyCallback: func(ctx charmssh.Context, ptyReq charmssh.Pty) bool {
			ctx.SetValue(ctxKeyPTYReq, ptyReq)
			return true
		},
		SessionRequestCallback: func(sess charmssh.Session, _ string) bool {
			// Capture the window-change channel synchronously before the session
			// handler goroutine starts to avoid racing with window-change updates.
			_, winCh, _ := sess.Pty()
			if winCh != nil {
				sess.Context().SetValue(ctxKeyWinCh, winCh)
			}

			return true
		},
		LocalPortForwardingCallback: func(_ charmssh.Context, _ string, _ uint32) bool {
			return true
		},
		ChannelHandlers: map[string]charmssh.ChannelHandler{
			"session":      charmssh.DefaultSessionHandler,
			"direct-tcpip": s.handleDirectTCPIP,
		},
		SubsystemHandlers: map[string]charmssh.SubsystemHandler{
			"sftp": func(sess charmssh.Session) {
				runTrackedSession(sess, s.handleSFTP)
			},
		},
	}
	srv.AddHostKey(hostSigner)

	shutdownDone := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(shutdownDone)

		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		shutdownErr := srv.Shutdown(shutdownCtx)
		if shutdownErr != nil {
			_ = srv.Close()
		}
	})

	err = srv.Serve(listener)

	if !stop() {
		<-shutdownDone
	}

	sessionMu.Lock()
	sessionClosing = true
	sessionMu.Unlock()
	sessionWG.Wait()

	if errors.Is(err, charmssh.ErrServerClosed) || errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
		return nil //nolint:nilerr // graceful server shutdown
	}

	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}

	return nil
}

func (s *Server) handleDirectTCPIP(srv *charmssh.Server, conn *gossh.ServerConn, newChan gossh.NewChannel, ctx charmssh.Context) {
	if s.supervisor == nil {
		charmssh.DirectTCPIPHandler(srv, conn, newChan, ctx)
		return
	}

	charmssh.DirectTCPIPHandler(srv, conn, activityNewChannel{
		NewChannel: newChan,
		supervisor: s.supervisor,
	}, ctx)
}

type activityNewChannel struct {
	gossh.NewChannel

	supervisor *rckube.Supervisor
}

func (c activityNewChannel) Accept() (gossh.Channel, <-chan *gossh.Request, error) {
	ch, reqs, err := c.NewChannel.Accept()
	if err != nil {
		return nil, nil, fmt.Errorf("accept direct-tcpip channel: %w", err)
	}

	return activityChannel{
		Channel: ch,
		end:     c.supervisor.BeginActivity(),
	}, reqs, nil
}

type activityChannel struct {
	gossh.Channel

	end func()
}

func (c activityChannel) Close() error {
	c.end()

	err := c.Channel.Close()
	if err != nil {
		return fmt.Errorf("close direct-tcpip channel: %w", err)
	}

	return nil
}
