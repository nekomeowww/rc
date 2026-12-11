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
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func encodeCredentialBundlePEM(tb testing.TB, src *StaticSource) []byte {
	tb.Helper()

	svid, err := src.GetX509SVID()
	require.NoError(tb, err)

	keyDER, err := x509.MarshalPKCS8PrivateKey(svid.PrivateKey)
	require.NoError(tb, err)

	out := pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: keyDER,
	})

	for _, cert := range svid.Certificates {
		out = append(out, pem.EncodeToMemory(&pem.Block{
			Type:  "CERTIFICATE",
			Bytes: cert.Raw,
		})...)
	}

	return out
}

func TestFileX509SourceLoadAndMTLSHandshake(t *testing.T) {
	t.Parallel()

	td := spiffeid.RequireTrustDomainFromString("cluster.example.com")
	peerTD := spiffeid.RequireTrustDomainFromString("peer.example.com")
	ca := NewTestCA(t, td)
	peerCA := NewTestCA(t, peerTD)

	serverID := spiffeid.RequireFromString("spiffe://cluster.example.com/ns/team-a/ws/demo")
	clientID := spiffeid.RequireFromString("spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway")

	serverStatic := ca.CreateX509Source(t, serverID)
	clientStatic := ca.CreateX509Source(t, clientID)

	credDir := t.TempDir()
	require.NoError(t, os.WriteFile(
		filepath.Join(credDir, CredentialBundleFile),
		encodeCredentialBundlePEM(t, serverStatic),
		0o600,
	))
	require.NoError(t, os.WriteFile(
		filepath.Join(credDir, td.Name()+TrustBundleFileSuffix),
		ca.CertPEM(),
		0o600,
	))
	require.NoError(t, os.WriteFile(
		filepath.Join(credDir, peerTD.Name()+TrustBundleFileSuffix),
		peerCA.CertPEM(),
		0o600,
	))

	fileSrc, err := NewFileX509Source(t.Context(), credDir)
	require.NoError(t, err)

	defer func() { _ = fileSrc.Close() }()

	svid, err := fileSrc.GetX509SVID()
	require.NoError(t, err)
	assert.Equal(t, serverID, svid.ID)
	assert.Len(t, svid.Certificates, 1)

	bundle, err := fileSrc.GetX509BundleForTrustDomain(td)
	require.NoError(t, err)
	assert.Len(t, bundle.X509Authorities(), 1)

	peerBundle, err := fileSrc.GetX509BundleForTrustDomain(peerTD)
	require.NoError(t, err)
	assert.Len(t, peerBundle.X509Authorities(), 1)

	// Verify real TLS 1.3 mTLS handshake using FileX509Source as the server source.
	serverTLS := MTLSServerConfig(fileSrc, clientID, []string{"h2"})
	clientTLS := MTLSClientConfig(clientStatic, serverID, []string{"h2"})

	ln, err := tls.Listen("tcp", "127.0.0.1:0", serverTLS)
	require.NoError(t, err)

	defer func() { _ = ln.Close() }()

	serverErrCh := make(chan error, 1)

	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			serverErrCh <- acceptErr
			return
		}

		defer func() { _ = conn.Close() }()

		tlsConn, ok := conn.(*tls.Conn)
		if !ok {
			serverErrCh <- net.ErrClosed
			return
		}

		serverErrCh <- tlsConn.Handshake()
	}()

	conn, err := tls.Dial("tcp", ln.Addr().String(), clientTLS)
	require.NoError(t, err)
	assert.Equal(t, uint16(tls.VersionTLS13), conn.ConnectionState().Version)
	require.NoError(t, conn.Close())
	require.NoError(t, <-serverErrCh)
}

func TestFileX509SourceReloadsAtomicSymlinkRotation(t *testing.T) {
	t.Parallel()

	td := spiffeid.RequireTrustDomainFromString("cluster.example.com")
	ca1 := NewTestCA(t, td)
	ca2 := NewTestCA(t, td)

	wsID := spiffeid.RequireFromString("spiffe://cluster.example.com/ns/team-a/ws/demo")
	svid1Static := ca1.CreateX509Source(t, wsID)
	svid2Static := ca2.CreateX509Source(t, wsID)

	svid1, err := svid1Static.GetX509SVID()
	require.NoError(t, err)
	svid2, err := svid2Static.GetX509SVID()
	require.NoError(t, err)

	// Simulate Kubernetes projected volume layout:
	//   <credDir>/..data -> ..v1
	//   <credDir>/credential-bundle.private-key.x509.pem -> ..data/credential-bundle.private-key.x509.pem
	//   <credDir>/cluster.example.com.spiffe-trust-bundle.x509.pem -> ..data/cluster.example.com.spiffe-trust-bundle.x509.pem
	credDir := t.TempDir()
	v1Dir := filepath.Join(credDir, "..v1")
	v2Dir := filepath.Join(credDir, "..v2")

	require.NoError(t, os.Mkdir(v1Dir, 0o700))
	require.NoError(t, os.Mkdir(v2Dir, 0o700))

	bundleFile := td.Name() + TrustBundleFileSuffix

	require.NoError(t, os.WriteFile(filepath.Join(v1Dir, CredentialBundleFile), encodeCredentialBundlePEM(t, svid1Static), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(v1Dir, bundleFile), ca1.CertPEM(), 0o600))

	require.NoError(t, os.WriteFile(filepath.Join(v2Dir, CredentialBundleFile), encodeCredentialBundlePEM(t, svid2Static), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(v2Dir, bundleFile), ca2.CertPEM(), 0o600))

	dataLink := filepath.Join(credDir, "..data")
	require.NoError(t, os.Symlink("..v1", dataLink))
	require.NoError(t, os.Symlink(filepath.Join("..data", CredentialBundleFile), filepath.Join(credDir, CredentialBundleFile)))
	require.NoError(t, os.Symlink(filepath.Join("..data", bundleFile), filepath.Join(credDir, bundleFile)))

	src, err := newFileX509Source(t.Context(), credDir, 20*time.Millisecond)
	require.NoError(t, err)

	defer func() { _ = src.Close() }()

	initial, err := src.GetX509SVID()
	require.NoError(t, err)
	require.Equal(t, svid1.Certificates[0].SerialNumber, initial.Certificates[0].SerialNumber)

	// Atomically rotate ..data -> ..v2 (same rename pattern kubelet uses).
	tmpLink := filepath.Join(credDir, "..data_tmp")
	require.NoError(t, os.Symlink("..v2", tmpLink))

	if runtime.GOOS == "windows" {
		// Windows os.Rename cannot atomically replace an existing directory symlink.
		require.NoError(t, os.Remove(dataLink))
	}

	require.NoError(t, os.Rename(tmpLink, dataLink))

	require.Eventually(t, func() bool {
		cur, getErr := src.GetX509SVID()
		if getErr != nil {
			return false
		}

		return cur.Certificates[0].SerialNumber.Cmp(svid2.Certificates[0].SerialNumber) == 0
	}, 2*time.Second, 15*time.Millisecond, "expected FileX509Source to pick up rotated SVID")

	rotatedBundle, err := src.GetX509BundleForTrustDomain(td)
	require.NoError(t, err)
	require.Len(t, rotatedBundle.X509Authorities(), 1)
	assert.True(t, rotatedBundle.X509Authorities()[0].Equal(ca2.cert))

	// Corrupting the file later must fail reload without wiping out the last known good SVID.
	require.NoError(t, os.WriteFile(filepath.Join(v2Dir, CredentialBundleFile), []byte("not-a-pem"), 0o600))
	require.Error(t, src.reload(), "corrupt credential bundle must be rejected during reload")

	stillGood, err := src.GetX509SVID()
	require.NoError(t, err)
	assert.Equal(t, svid2.Certificates[0].SerialNumber, stillGood.Certificates[0].SerialNumber)

	// Close stops reloading and rejects subsequent reads.
	require.NoError(t, src.Close())
	require.NoError(t, src.Close())

	_, err = src.GetX509SVID()
	require.Error(t, err)

	_, err = src.GetX509BundleForTrustDomain(td)
	require.Error(t, err)
}

func TestFileX509SourceValidationErrors(t *testing.T) {
	t.Parallel()

	t.Run("EmptyDir", func(t *testing.T) {
		t.Parallel()

		_, err := NewFileX509Source(t.Context(), "   ")
		require.Error(t, err)
	})

	t.Run("MissingCredentialBundle", func(t *testing.T) {
		t.Parallel()

		_, err := NewFileX509Source(t.Context(), t.TempDir())
		require.Error(t, err)
	})

	t.Run("MissingTrustBundles", func(t *testing.T) {
		t.Parallel()

		td := spiffeid.RequireTrustDomainFromString("cluster.example.com")
		ca := NewTestCA(t, td)
		src := ca.CreateX509Source(t, spiffeid.RequireFromString("spiffe://cluster.example.com/ns/team-a/ws/demo"))

		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, CredentialBundleFile), encodeCredentialBundlePEM(t, src), 0o600))

		_, err := NewFileX509Source(t.Context(), dir)
		require.Error(t, err)
	})

	t.Run("MissingPrivateKey", func(t *testing.T) {
		t.Parallel()

		td := spiffeid.RequireTrustDomainFromString("cluster.example.com")
		ca := NewTestCA(t, td)

		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, CredentialBundleFile), ca.CertPEM(), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, td.Name()+TrustBundleFileSuffix), ca.CertPEM(), 0o600))

		_, err := NewFileX509Source(t.Context(), dir)
		require.Error(t, err)
	})
}
