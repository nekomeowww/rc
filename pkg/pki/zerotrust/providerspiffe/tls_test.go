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

package providerspiffe

import (
	"crypto/tls"
	"net"
	"testing"

	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/spiffe/go-spiffe/v2/spiffetls/tlsconfig"
	"github.com/stretchr/testify/require"
)

func TestMTLSHandshakeAuthorizesIDAndALPN(t *testing.T) {
	t.Parallel()

	td := spiffeid.RequireTrustDomainFromString("cluster.rc.internal")
	ca := NewTestCA(t, td)

	gwID := spiffeid.RequireFromString("spiffe://cluster.rc.internal/ns/rc-system/sa/data-plane-gateway")
	wsID, err := WorkspaceID(td, "team-a", "dev-abc")
	require.NoError(t, err)
	otherWsID, err := WorkspaceID(td, "team-a", "dev-other")
	require.NoError(t, err)

	gwSrc := ca.CreateX509Source(t, gwID)
	wsSrc := ca.CreateX509Source(t, wsID)
	otherWsSrc := ca.CreateX509Source(t, otherWsID)

	runHandshake := func(serverCfg, clientCfg *tls.Config) (tls.ConnectionState, error) {
		c1, c2 := net.Pipe()
		defer func() { _ = c1.Close() }()
		defer func() { _ = c2.Close() }()

		srvConn := tls.Server(c1, serverCfg)
		cliConn := tls.Client(c2, clientCfg)

		srvErrCh := make(chan error, 1)

		go func() {
			err := srvConn.Handshake()
			if err == nil {
				// Complete post-handshake alert exchange.
				var buf [1]byte

				_, _ = srvConn.Read(buf[:])
			}

			srvErrCh <- err
		}()

		cliErr := cliConn.Handshake()
		if cliErr == nil {
			_ = cliConn.Close()
		}

		srvErr := <-srvErrCh

		if cliErr != nil {
			return tls.ConnectionState{}, cliErr
		}

		if srvErr != nil {
			return tls.ConnectionState{}, srvErr
		}

		return cliConn.ConnectionState(), nil
	}

	t.Run("valid gateway to workspace HTTP/2", func(t *testing.T) {
		t.Parallel()

		state, err := runHandshake(
			MTLSServerConfig(wsSrc, gwID, nil),
			MTLSClientConfig(gwSrc, wsID, nil),
		)
		require.NoError(t, err)
		require.Equal(t, uint16(tls.VersionTLS13), state.Version)
		require.Equal(t, "h2", state.NegotiatedProtocol)
	})

	const testSSHProtocolALPN = "rc-ssh-v1"

	t.Run("valid gateway to workspace SSH ALPN", func(t *testing.T) {
		t.Parallel()

		state, err := runHandshake(
			MTLSServerConfig(wsSrc, gwID, []string{testSSHProtocolALPN}),
			MTLSClientConfig(gwSrc, wsID, []string{testSSHProtocolALPN}),
		)
		require.NoError(t, err)
		require.Equal(t, testSSHProtocolALPN, state.NegotiatedProtocol)
	})

	t.Run("rejects wrong client SPIFFE ID (compromised workspace impersonating gateway)", func(t *testing.T) {
		t.Parallel()

		_, err := runHandshake(
			MTLSServerConfig(wsSrc, gwID, nil),
			MTLSClientConfig(otherWsSrc, wsID, nil),
		)
		require.Error(t, err)
	})

	t.Run("rejects wrong server SPIFFE ID (workspace A impersonating workspace B)", func(t *testing.T) {
		t.Parallel()

		_, err := runHandshake(
			MTLSServerConfig(otherWsSrc, gwID, nil),
			MTLSClientConfig(gwSrc, wsID, nil),
		)
		require.Error(t, err)
	})

	t.Run("rejects wrong ALPN on SSH listener", func(t *testing.T) {
		t.Parallel()

		// Client offers h2 instead of rc-ssh-v1.
		badClientCfg := tlsconfig.MTLSClientConfig(gwSrc, gwSrc, tlsconfig.AuthorizeID(wsID))
		badClientCfg.MinVersion = tls.VersionTLS13
		badClientCfg.NextProtos = []string{"h2"}

		_, err := runHandshake(
			MTLSServerConfig(wsSrc, gwID, []string{testSSHProtocolALPN}),
			badClientCfg,
		)
		require.Error(t, err)
	})

	t.Run("zerotrust.Provider adapter produces valid mTLS configs", func(t *testing.T) {
		t.Parallel()

		gwProvider, provErr := NewProvider(gwSrc)
		require.NoError(t, provErr)
		wsProvider, provErr := NewProvider(wsSrc)
		require.NoError(t, provErr)

		srvCfg, cfgErr := wsProvider.MTLSServerConfig(gwID.String(), nil)
		require.NoError(t, cfgErr)
		cliCfg, cfgErr := gwProvider.MTLSClientConfig(wsID.String(), nil)
		require.NoError(t, cfgErr)

		state, hsErr := runHandshake(srvCfg, cliCfg)
		require.NoError(t, hsErr)
		require.Equal(t, uint16(tls.VersionTLS13), state.Version)
	})
}
