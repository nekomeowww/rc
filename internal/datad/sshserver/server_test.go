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

package sshserver

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
	"github.com/nekomeowww/rc/pkg/sshproto"
)

func TestAuthorizedKeysParsingAndMatching(t *testing.T) {
	t.Parallel()

	pub1, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	sshPub1, err := ssh.NewPublicKey(pub1)
	require.NoError(t, err)

	pub2, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	sshPub2, err := ssh.NewPublicKey(pub2)
	require.NoError(t, err)

	pub3, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	sshPub3, err := ssh.NewPublicKey(pub3)
	require.NoError(t, err)

	entries := []string{
		"# comment line\n\nnot-a-valid-key\n" + string(ssh.MarshalAuthorizedKey(sshPub1)),
		string(ssh.MarshalAuthorizedKey(sshPub2)),
	}
	allowed := sshproto.ParseAuthorizedKeys(entries)
	require.Len(t, allowed, 2)

	assert.True(t, sshproto.MatchAuthorizedKey(sshPub1, allowed))
	assert.True(t, sshproto.MatchAuthorizedKey(sshPub2, allowed))
	assert.False(t, sshproto.MatchAuthorizedKey(sshPub3, allowed))
	assert.False(t, sshproto.MatchAuthorizedKey(nil, allowed))
	assert.False(t, sshproto.MatchAuthorizedKey(sshPub1, nil))
}

func TestIsValidEnvVar(t *testing.T) {
	t.Parallel()

	assert.True(t, isValidEnvVar("TERM", "xterm-256color"))
	assert.True(t, isValidEnvVar("MY_CUSTOM_VAR", "hello=world"))
	assert.False(t, isValidEnvVar("", "val"))
	assert.False(t, isValidEnvVar("BAD=NAME", "val"))
	assert.False(t, isValidEnvVar("BAD\x00NAME", "val"))
	assert.False(t, isValidEnvVar("TERM", "xterm\x00evil"))
}

func TestServerEnforcesMTLSAndALPN(t *testing.T) {
	t.Parallel()

	ln, gwSrc, rogueSrc, wsID, _ := startSSHServer(t)

	const testUser = "test"

	// 1. Plaintext TCP (no TLS) must be rejected.
	plainConn, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	require.NoError(t, err)
	_, _, _, err = ssh.NewClientConn(plainConn, ln.Addr().String(), &ssh.ClientConfig{ //nolint:dogsled // handshake failure test only checks err
		User:            testUser,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // test
		Timeout:         2 * time.Second,
	})
	require.Error(t, err, "plaintext SSH without mTLS must be rejected")

	_ = plainConn.Close()

	// 2. TLS with wrong ALPN ("h2") must fail ALPN negotiation or be closed.
	wrongALPNCfg := providerspiffe.MTLSClientConfig(gwSrc, wsID, []string{"h2"})

	wrongALPNConn, err := tls.Dial("tcp", ln.Addr().String(), wrongALPNCfg)
	if err == nil {
		_, _, _, sshErr := ssh.NewClientConn(wrongALPNConn, ln.Addr().String(), &ssh.ClientConfig{
			User:            testUser,
			HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // test
			Timeout:         2 * time.Second,
		})
		require.Error(t, sshErr, "mTLS with non-SSH ALPN must be rejected")

		_ = wrongALPNConn.Close()
	}

	// 3. TLS without client cert must fail handshake.
	noClientCertCfg := &tls.Config{
		MinVersion: tls.VersionTLS13,
		NextProtos: []string{sshproto.ProtocolALPN},
		// Trust the CA, but present no client certificate.
		InsecureSkipVerify: true, //nolint:gosec // test verifies server rejects missing client cert
	}

	noCertConn, err := tls.Dial("tcp", ln.Addr().String(), noClientCertCfg)
	if err == nil {
		// TLS 1.3 delivers client-cert rejection on first read.
		buf := make([]byte, 16)
		_ = noCertConn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, readErr := noCertConn.Read(buf)
		require.Error(t, readErr, "TLS without client cert must be rejected")

		_ = noCertConn.Close()
	}

	// 4. CA-signed client cert with wrong SPIFFE ID must be rejected.
	wrongIDCfg := providerspiffe.MTLSClientConfig(rogueSrc, wsID, []string{sshproto.ProtocolALPN})

	wrongIDConn, err := tls.Dial("tcp", ln.Addr().String(), wrongIDCfg)
	if err == nil {
		_, _, _, sshErr := ssh.NewClientConn(wrongIDConn, ln.Addr().String(), &ssh.ClientConfig{
			User:            testUser,
			HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // test
			Timeout:         2 * time.Second,
		})
		require.Error(t, sshErr, "mTLS client cert with non-gateway SPIFFE ID must be rejected")

		_ = wrongIDConn.Close()
	}
}

func TestDirectTCPIPAndSFTPKeepsActivityAdvancing(t *testing.T) {
	t.Parallel()

	t.Run("DirectTCPIP", func(t *testing.T) {
		t.Parallel()

		tmp := t.TempDir()
		supervisor := rcsupervisor.New(filepath.Join(tmp, "state"), 2*time.Second, rcsupervisor.WithRoots(tmp, tmp, filepath.Join(tmp, "run")))
		t.Cleanup(supervisor.Shutdown)

		srv := NewServer(supervisor, tmp, tmp)
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)

		ctx, cancel := context.WithCancel(context.Background())

		errCh := make(chan error, 1)

		go func() {
			errCh <- srv.ServeListener(ctx, ln, Config{
				Insecure:         true,
				HomeDir:          tmp,
				WorkspaceDir:     tmp,
				HandshakeTimeout: 2 * time.Second,
			})
		}()

		t.Cleanup(func() {
			cancel()
			require.NoError(t, <-errCh)
		})

		targetLn, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = targetLn.Close() })

		accepted := make(chan net.Conn, 1)

		go func() {
			conn, acceptErr := targetLn.Accept()
			if acceptErr == nil {
				accepted <- conn
			}
		}()

		client, err := ssh.Dial("tcp", ln.Addr().String(), &ssh.ClientConfig{
			User:            "test",
			HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // test
			Timeout:         2 * time.Second,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = client.Close() })

		fwdConn, err := client.Dial("tcp", targetLn.Addr().String())
		require.NoError(t, err)

		serverSide := <-accepted

		t.Cleanup(func() { _ = serverSide.Close() })

		first := supervisor.LastActivity()

		time.Sleep(15 * time.Millisecond)

		second := supervisor.LastActivity()
		assert.True(t, second.After(first), "open direct-tcpip tunnel should keep advancing supervisor activity")

		require.NoError(t, fwdConn.Close())
		require.NoError(t, serverSide.Close())

		require.Eventually(t, func() bool {
			settled := supervisor.LastActivity()

			time.Sleep(15 * time.Millisecond)

			return settled.Equal(supervisor.LastActivity())
		}, time.Second, 20*time.Millisecond, "activity should stop advancing after direct-tcpip tunnel closes")
	})

	t.Run("SFTP", func(t *testing.T) {
		t.Parallel()

		tmp := t.TempDir()
		supervisor := rcsupervisor.New(filepath.Join(tmp, "state"), 2*time.Second, rcsupervisor.WithRoots(tmp, tmp, filepath.Join(tmp, "run")))
		t.Cleanup(supervisor.Shutdown)

		srv := NewServer(supervisor, tmp, tmp)
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)

		ctx, cancel := context.WithCancel(context.Background())

		errCh := make(chan error, 1)

		go func() {
			errCh <- srv.ServeListener(ctx, ln, Config{
				Insecure:         true,
				HomeDir:          tmp,
				WorkspaceDir:     tmp,
				HandshakeTimeout: 2 * time.Second,
			})
		}()

		t.Cleanup(func() {
			cancel()
			require.NoError(t, <-errCh)
		})

		client, err := ssh.Dial("tcp", ln.Addr().String(), &ssh.ClientConfig{
			User:            "test",
			HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // test
			Timeout:         2 * time.Second,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = client.Close() })

		sftpClient, err := sftp.NewClient(client)
		require.NoError(t, err)

		_, err = sftpClient.ReadDir(".")
		require.NoError(t, err)

		first := supervisor.LastActivity()

		time.Sleep(15 * time.Millisecond)

		second := supervisor.LastActivity()
		assert.True(t, second.After(first), "open SFTP session should keep advancing supervisor activity")

		require.NoError(t, sftpClient.Close())

		require.Eventually(t, func() bool {
			settled := supervisor.LastActivity()

			time.Sleep(15 * time.Millisecond)

			return settled.Equal(supervisor.LastActivity())
		}, time.Second, 20*time.Millisecond, "activity should stop advancing after SFTP session closes")
	})
}

func startSSHServer(tb testing.TB) (net.Listener, *providerspiffe.StaticSource, *providerspiffe.StaticSource, spiffeid.ID, string) {
	tb.Helper()
	tmp := tb.TempDir()
	td := spiffeid.RequireTrustDomainFromString("test.rc.internal")
	ca := providerspiffe.NewTestCA(tb, td)
	gwID := spiffeid.RequireFromString("spiffe://test.rc.internal/ns/rc-system/sa/data-plane-gateway")
	wsID, err := providerspiffe.WorkspaceID(td, "team-a", "ws-1")
	require.NoError(tb, err)

	rogueID := spiffeid.RequireFromString("spiffe://test.rc.internal/ns/team-a/ws/rogue")

	gwSrc := ca.CreateX509Source(tb, gwID)
	wsSrc := ca.CreateX509Source(tb, wsID)
	rogueSrc := ca.CreateX509Source(tb, rogueID)

	supervisor := rcsupervisor.New(filepath.Join(tmp, "state"), 2*time.Second, rcsupervisor.WithRoots(tmp, tmp, filepath.Join(tmp, "run")))
	tb.Cleanup(supervisor.Shutdown)

	srv := NewServer(supervisor, tmp, tmp)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(tb, err)

	ctx, cancel := context.WithCancel(context.Background())

	errCh := make(chan error, 1)

	go func() {
		errCh <- srv.ServeListener(ctx, ln, Config{
			SPIFFESource:          wsSrc,
			AllowedClientSPIFFEID: gwID,
			HomeDir:               tmp,
			WorkspaceDir:          tmp,
			HandshakeTimeout:      2 * time.Second,
		})
	}()

	tb.Cleanup(func() {
		cancel()
		require.NoError(tb, <-errCh)
	})

	return ln, gwSrc, rogueSrc, wsID, tmp
}

func TestSFTPRoundTripAndConcurrentTransfers(t *testing.T) {
	t.Parallel()

	ln, gwSrc, _, wsID, _ := startSSHServer(t)
	addr := ln.Addr().String()
	cfg := providerspiffe.MTLSClientConfig(gwSrc, wsID, []string{sshproto.ProtocolALPN})

	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", addr, cfg)
	require.NoError(t, err)

	c, chans, reqs, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{
		User:            "sftp-agent",
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // The test verifies the server identity through mTLS.
		Timeout:         5 * time.Second,
	})
	require.NoError(t, err)

	client := ssh.NewClient(c, chans, reqs)
	t.Cleanup(func() { _ = client.Close() })

	fs, err := sftp.NewClient(client)
	require.NoError(t, err)
	t.Cleanup(func() { _ = fs.Close() })

	// Cover sub-packet, single-packet, and multi-packet (>256 KiB) transfers
	// concurrently across a single SFTP session to verify allocator page reuse
	// never corrupts overlapping or sequential payloads.
	sizes := []int{17, 4096, 64 << 10, 300 << 10, 512 << 10}

	var wg sync.WaitGroup

	errCh := make(chan error, 4)

	for worker := range 4 {
		wg.Add(1)

		go func(workerID int) {
			defer wg.Done()

			for round := range 3 {
				for sizeIdx, sz := range sizes {
					payload := make([]byte, sz)
					for i := range payload {
						payload[i] = byte((i*31 + workerID*17 + round*7 + sizeIdx*13) & 0xff)
					}

					// Use a relative SFTP path so pkg/sftp resolves it against
					// WorkspaceDir across POSIX and Windows (where filepath.Join
					// produces a drive-letter path that pkg/sftp treats as relative).
					name := fmt.Sprintf("w%d-r%d-s%d.bin", workerID, round, sz)

					wf, createErr := fs.Create(name)
					if createErr != nil {
						errCh <- fmt.Errorf("create %s: %w", name, createErr)

						return
					}

					n, writeErr := wf.Write(payload)
					closeErr := wf.Close()
					if writeErr != nil {
						errCh <- fmt.Errorf("write %s: %w", name, writeErr)

						return
					}

					if closeErr != nil {
						errCh <- fmt.Errorf("close written %s: %w", name, closeErr)

						return
					}

					if n != sz {
						errCh <- fmt.Errorf("short write %s: wrote %d of %d bytes", name, n, sz)

						return
					}

					rf, openErr := fs.Open(name)
					if openErr != nil {
						errCh <- fmt.Errorf("open %s: %w", name, openErr)

						return
					}

					got, readErr := io.ReadAll(rf)
					readCloseErr := rf.Close()
					if readErr != nil {
						errCh <- fmt.Errorf("read %s: %w", name, readErr)

						return
					}

					if readCloseErr != nil {
						errCh <- fmt.Errorf("close read %s: %w", name, readCloseErr)

						return
					}

					if !bytes.Equal(payload, got) {
						errCh <- fmt.Errorf("payload mismatch for %s (got %d bytes, want %d)", name, len(got), len(payload))

						return
					}
				}
			}
		}(worker)
	}

	wg.Wait()
	close(errCh)

	for workerErr := range errCh {
		require.NoError(t, workerErr)
	}
}

func BenchmarkSSH(b *testing.B) {
	ln, src, _, id, root := startSSHServer(b)
	addr := ln.Addr().String()
	cfg := providerspiffe.MTLSClientConfig(src, id, []string{sshproto.ProtocolALPN})
	dial := func(b *testing.B) *ssh.Client {
		b.Helper()

		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", addr, cfg)
		if err != nil {
			b.Fatal(err)
		}

		c, chans, reqs, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{
			User:            "agent",
			HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // The test verifies the server identity through mTLS.
		})
		if err != nil {
			b.Fatal(err)
		}

		return ssh.NewClient(c, chans, reqs)
	}
	b.Run("HandshakeMTLS", func(b *testing.B) {
		for b.Loop() {
			_ = dial(b).Close()
		}
	})
	client := dial(b)
	b.Cleanup(func() { _ = client.Close() })
	b.Run("Exec", func(b *testing.B) {
		if runtime.GOOS == "windows" {
			b.Skip("requires POSIX true")
		}

		for b.Loop() {
			session, err := client.NewSession()
			if err != nil {
				b.Fatal(err)
			}

			err = session.Run("true")
			_ = session.Close()
			if err != nil {
				b.Fatal(err)
			}
		}
	})

	path := filepath.Join(root, "file")

	const size = 64 << 10
	require.NoError(b, os.WriteFile(path, make([]byte, size), 0o600))

	fs, err := sftp.NewClient(client)
	require.NoError(b, err)
	b.Cleanup(func() { _ = fs.Close() })
	b.Run("SFTPStat", func(b *testing.B) {
		for b.Loop() {
			info, err := fs.Stat(path)
			if err != nil || info.Size() != size {
				b.Fatalf("stat: %v", err)
			}
		}
	})
	b.Run("SFTPRead64KiB", func(b *testing.B) {
		for b.Loop() {
			file, err := fs.Open(path)
			if err != nil {
				b.Fatal(err)
			}

			n, err := io.Copy(io.Discard, file)
			_ = file.Close()
			if err != nil || n != size {
				b.Fatalf("read %d bytes: %v", n, err)
			}
		}
	})

	b.Run("SFTPWrite64KiB", func(b *testing.B) {
		dst := filepath.Join(root, "upload")

		payload := make([]byte, size)
		for b.Loop() {
			file, err := fs.Create(dst)
			if err != nil {
				b.Fatal(err)
			}

			n, err := file.Write(payload)
			closeErr := file.Close()
			if err != nil || closeErr != nil || n != size {
				b.Fatalf("write %d bytes: %v, close: %v", n, err, closeErr)
			}
		}
	})
}
