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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/url"
	"testing"
	"time"

	"github.com/spiffe/go-spiffe/v2/bundle/x509bundle"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/spiffe/go-spiffe/v2/svid/x509svid"
	"github.com/stretchr/testify/require"
)

// TestCA is an in-memory SPIFFE X.509 CA for unit tests and local emulators.
type TestCA struct {
	td      spiffeid.TrustDomain
	cert    *x509.Certificate
	certPEM []byte
	key     *ecdsa.PrivateKey
	bundle  *x509bundle.Bundle
}

// NewEphemeralCA creates an in-memory SPIFFE CA for td (usable outside testing.TB, e.g. emulators).
func NewEphemeralCA(td spiffeid.TrustDomain) (*TestCA, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate key: %w", err)
	}

	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-spiffe-ca-" + td.Name()},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, fmt.Errorf("create certificate: %w", err)
	}

	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("parse certificate: %w", err)
	}

	return &TestCA{
		td:      td,
		cert:    cert,
		certPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		key:     key,
		bundle:  x509bundle.FromX509Authorities(td, []*x509.Certificate{cert}),
	}, nil
}

// NewTestCA creates an in-memory SPIFFE CA for td, failing the test on error.
func NewTestCA(tb testing.TB, td spiffeid.TrustDomain) *TestCA {
	tb.Helper()

	ca, err := NewEphemeralCA(td)
	require.NoError(tb, err)

	return ca
}

// Bundle returns the CA's X.509 trust bundle.
func (c *TestCA) Bundle() *x509bundle.Bundle {
	return c.bundle
}

// CertPEM returns the CA root certificate in PEM format.
func (c *TestCA) CertPEM() []byte {
	return c.certPEM
}

// IssueX509Source mints an in-memory StaticSource for the given SPIFFE ID.
func (c *TestCA) IssueX509Source(id spiffeid.ID) (*StaticSource, error) {
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate key: %w", err)
	}

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return nil, fmt.Errorf("int: %w", err)
	}

	serial.Add(serial, big.NewInt(2))

	uri, err := url.Parse(id.String())
	if err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}

	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		URIs:         []*url.URL{uri},
		NotBefore:    now.Add(-5 * time.Minute),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, c.cert, &leafKey.PublicKey, c.key)
	if err != nil {
		return nil, fmt.Errorf("create certificate: %w", err)
	}

	leafCert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("parse certificate: %w", err)
	}

	svid := &x509svid.SVID{
		ID:           id,
		Certificates: []*x509.Certificate{leafCert},
		PrivateKey:   leafKey,
	}

	return NewStaticSource(svid, c.bundle), nil
}

// CreateX509Source mints an in-memory StaticSource for the given SPIFFE ID, failing the test on error.
func (c *TestCA) CreateX509Source(tb testing.TB, id spiffeid.ID) *StaticSource {
	tb.Helper()

	src, err := c.IssueX509Source(id)
	require.NoError(tb, err)

	return src
}

// IssueEdgeTLSKeyPair mints an external DNS server certificate (for testing edge TLS listeners).
func (c *TestCA) IssueEdgeTLSKeyPair(tb testing.TB, dnsName string) tls.Certificate {
	tb.Helper()

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(tb, err)
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	require.NoError(tb, err)
	serial.Add(serial, big.NewInt(2))

	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: dnsName},
		DNSNames:     []string{dnsName},
		NotBefore:    now.Add(-5 * time.Minute),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, c.cert, &leafKey.PublicKey, c.key)
	require.NoError(tb, err)

	return tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  leafKey,
	}
}
