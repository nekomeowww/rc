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

package gateway

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/time/rate"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/nekomeowww/rc/internal/metrics"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
	"github.com/nekomeowww/rc/pkg/ratelimit"
	"github.com/nekomeowww/rc/pkg/sshproto"
)

func (s *SSHServer) dialUpstream(ctx context.Context, target Target) (*ssh.Client, error) {
	dialCtx, cancel := context.WithTimeout(ctx, s.upstreamDialTimeout)
	defer cancel()

	var (
		rawConn net.Conn
		err     error
	)

	if target.Insecure { //nolint:nestif // legacy multi-step branch
		dialer := &net.Dialer{Timeout: s.upstreamDialTimeout}

		rawConn, err = dialer.DialContext(dialCtx, "tcp", target.SSHAddress)
		if err != nil {
			return nil, fmt.Errorf("dial insecure ssh upstream: %w", err)
		}
	} else {
		if s.spiffeSource == nil {
			return nil, errors.New("SPIFFE X509Source is not configured on SSH gateway")
		}

		if target.SPIFFEID.IsZero() {
			return nil, fmt.Errorf("target %s/%s has no SPIFFE ID", target.Namespace, target.Name)
		}

		tlsCfg := providerspiffe.MTLSClientConfig(s.spiffeSource, target.SPIFFEID, []string{sshproto.ProtocolALPN})
		tlsDialer := &tls.Dialer{
			NetDialer: &net.Dialer{Timeout: s.upstreamDialTimeout},
			Config:    tlsCfg,
		}

		rawConn, err = tlsDialer.DialContext(dialCtx, "tcp", target.SSHAddress)
		if err != nil {
			return nil, fmt.Errorf("dial SPIFFE mTLS ssh upstream: %w", err)
		}

		if tlsConn, ok := rawConn.(*tls.Conn); ok {
			if tlsConn.ConnectionState().NegotiatedProtocol != sshproto.ProtocolALPN {
				_ = rawConn.Close()
				return nil, fmt.Errorf("unexpected upstream ALPN %q", tlsConn.ConnectionState().NegotiatedProtocol)
			}
		}
	}

	err = rawConn.SetDeadline(time.Now().Add(s.upstreamDialTimeout))
	if err != nil {
		_ = rawConn.Close()
		return nil, fmt.Errorf("set deadline: %w", err)
	}

	clientCfg := &ssh.ClientConfig{
		User: target.Name,
		// The outer transport is TLS 1.3 mTLS authenticated against the Data Plane
		// CA and pinned to <name>.<namespace>.workspace.rc.ayaka.io, so the
		// ephemeral in-Pod SSH host key does not carry the trust root.
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // Transport identity is enforced by TLS 1.3 mTLS.
		Timeout:         s.upstreamDialTimeout,
	}

	c, chans, reqs, err := ssh.NewClientConn(rawConn, target.SSHAddress, clientCfg)
	if err != nil {
		_ = rawConn.Close()
		return nil, fmt.Errorf("ssh handshake with upstream: %w", err)
	}

	_ = rawConn.SetDeadline(time.Time{})

	return ssh.NewClient(c, chans, reqs), nil
}

func handleGatewayGlobalRequests(reqs <-chan *ssh.Request) {
	for req := range reqs {
		switch req.Type {
		case "keepalive@openssh.com":
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
}

// rejectAndClose rejects any immediate channel request with reason and closes
// the connection after a short bounded grace period so clients targeting a
// suspended Workspace cannot hold Gateway connection slots indefinitely.
func rejectAndClose(rawConn net.Conn, serverConn *ssh.ServerConn, chans <-chan ssh.NewChannel, reqs <-chan *ssh.Request, reason string) {
	go ssh.DiscardRequests(reqs)

	_ = rawConn.SetDeadline(time.Now().Add(defaultSSHRejectGraceTimeout))

	timer := time.AfterFunc(defaultSSHRejectGraceTimeout, func() {
		_ = serverConn.Close()
	})
	defer timer.Stop()

	for nc := range chans {
		_ = nc.Reject(ssh.ConnectionFailed, reason)
		_ = serverConn.Close()

		return
	}
}

func proxyChannel(
	ctx context.Context,
	namespace string,
	workspace string,
	newChan ssh.NewChannel,
	upstream *ssh.Client,
	bandwidthLimiter *rate.Limiter,
	gwMetrics *metrics.GatewayMetrics,
) {
	chanType := newChan.ChannelType()

	upChan, upReqs, err := upstream.OpenChannel(chanType, newChan.ExtraData())
	if err != nil {
		gwMetrics.RecordError(ctx, metrics.ProtocolSSH, metrics.DatadErrorUpstreamError)
		ctrl.Log.WithName("data-plane-gateway").Error(err, "Failed to open upstream SSH channel", "namespace", namespace, "workspace", workspace, "protocol", metrics.ProtocolSSH, "channelType", chanType, "reason", metrics.DatadErrorUpstreamError)

		if openErr, ok := errors.AsType[*ssh.OpenChannelError](err); ok {
			_ = newChan.Reject(openErr.Reason, openErr.Message)
		} else {
			_ = newChan.Reject(ssh.ConnectionFailed, err.Error())
		}

		return
	}

	downChan, downReqs, err := newChan.Accept()
	if err != nil {
		_ = upChan.Close()
		return
	}

	gwMetrics.AddActiveSSHChannel(ctx, chanType, 1)
	defer gwMetrics.AddActiveSSHChannel(ctx, chanType, -1)

	var once sync.Once

	closeBoth := func() {
		once.Do(func() {
			_ = downChan.Close()
			_ = upChan.Close()
		})
	}
	defer closeBoth()

	var downReqWG sync.WaitGroup

	downReqWG.Go(func() {
		for req := range downReqs {
			reqStart := time.Now()
			ok, sendErr := upChan.SendRequest(req.Type, req.WantReply, req.Payload)

			status := metrics.RequestStatusOK

			switch {
			case sendErr != nil:
				status = metrics.RequestStatusError
			case !ok:
				status = metrics.RequestStatusRejected
			}

			gwMetrics.RecordRequest(ctx, metrics.ProtocolSSH, status, normalizeSSHRequestType(req.Type), time.Since(reqStart))

			if sendErr != nil {
				gwMetrics.RecordError(ctx, metrics.ProtocolSSH, metrics.DatadErrorUpstreamError)
				ctrl.Log.WithName("data-plane-gateway").Error(sendErr, "Upstream SSH channel request failed", "namespace", namespace, "workspace", workspace, "protocol", metrics.ProtocolSSH, "requestType", normalizeSSHRequestType(req.Type), "reason", metrics.DatadErrorUpstreamError)
			}

			if req.WantReply {
				_ = req.Reply(sendErr == nil && ok, nil)
			}
		}

		closeBoth()
	})

	var downInWG sync.WaitGroup

	downInWG.Go(func() {
		dst := gwMetrics.CountingWriter(
			ctx,
			ratelimit.WrapThrottledWriter(ctx, upChan, bandwidthLimiter),
			metrics.ProtocolSSH,
			metrics.IODirectionReceive,
		)
		_, _ = io.Copy(dst, downChan)
		_ = upChan.CloseWrite()
	})

	upOutDone := make(chan struct{})
	go func() {
		defer close(upOutDone)

		var outWG sync.WaitGroup

		outWG.Add(2)

		go func() {
			defer outWG.Done()

			dst := gwMetrics.CountingWriter(
				ctx,
				ratelimit.WrapThrottledWriter(ctx, downChan, bandwidthLimiter),
				metrics.ProtocolSSH,
				metrics.IODirectionTransmit,
			)
			_, _ = io.Copy(dst, upChan)
		}()
		go func() {
			defer outWG.Done()

			dst := gwMetrics.CountingWriter(
				ctx,
				ratelimit.WrapThrottledWriter(ctx, downChan.Stderr(), bandwidthLimiter),
				metrics.ProtocolSSH,
				metrics.IODirectionTransmit,
			)
			_, _ = io.Copy(dst, upChan.Stderr())
		}()

		outWG.Wait()

		_ = downChan.CloseWrite()
	}()

	var deferred []*ssh.Request

	for req := range upReqs {
		if req.Type == "exit-status" || req.Type == "exit-signal" {
			deferred = append(deferred, req)
			continue
		}

		ok, sendErr := downChan.SendRequest(req.Type, req.WantReply, req.Payload)
		if req.WantReply {
			_ = req.Reply(sendErr == nil && ok, nil)
		}
	}

	<-upOutDone

	for _, req := range deferred {
		ok, sendErr := downChan.SendRequest(req.Type, req.WantReply, req.Payload)
		if req.WantReply {
			_ = req.Reply(sendErr == nil && ok, nil)
		}
	}

	closeBoth()
	downInWG.Wait()
	downReqWG.Wait()
}

func normalizeSSHRequestType(reqType string) string {
	switch reqType {
	case "exec", "shell", "subsystem", "pty-req", "window-change", "env", "signal", "xon-xoff", "break":
		return reqType
	case "keepalive@openssh.com":
		return "keepalive"
	default:
		return "other"
	}
}
