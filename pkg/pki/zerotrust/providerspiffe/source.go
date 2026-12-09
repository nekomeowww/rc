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
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spiffe/go-spiffe/v2/bundle/x509bundle"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/spiffe/go-spiffe/v2/svid/x509svid"
	"github.com/spiffe/go-spiffe/v2/workloadapi"

	"github.com/nekomeowww/rc/pkg/pki/zerotrust"
)

// X509Source supplies live X.509-SVIDs and trust bundles for mTLS handshakes.
// Satisfied by *workloadapi.X509Source and StaticSource (for tests/emulators).
type X509Source interface {
	x509svid.Source
	x509bundle.Source
	io.Closer
}

// NewX509Source connects to the SPIFFE Workload API at socketAddr and waits
// until the initial X.509-SVID and trust bundle have been fetched.
func NewX509Source(ctx context.Context, socketAddr string) (*workloadapi.X509Source, error) {
	socketAddr = strings.TrimSpace(socketAddr)
	if socketAddr == "" {
		socketAddr = DefaultSocketAddr
	}

	src, err := workloadapi.NewX509Source(ctx, workloadapi.WithClientOptions(workloadapi.WithAddr(socketAddr)))
	if err != nil {
		return nil, fmt.Errorf("initialize SPIFFE X509Source (%s): %w", socketAddr, err)
	}

	return src, nil
}

// Provider adapts an X509Source to the provider-agnostic zerotrust.Provider interface.
type Provider struct {
	source X509Source
}

var _ zerotrust.Provider = (*Provider)(nil)

// NewProvider wraps src as a zerotrust.Provider.
func NewProvider(src X509Source) (*Provider, error) {
	if src == nil {
		return nil, errors.New("SPIFFE X509Source is required")
	}

	return &Provider{source: src}, nil
}

// Source returns the underlying SPIFFE X509Source.
func (p *Provider) Source() X509Source {
	return p.source
}

// MTLSServerConfig implements zerotrust.Provider.
func (p *Provider) MTLSServerConfig(allowedClientID string, nextProtos []string) (*tls.Config, error) {
	id, err := spiffeid.FromString(strings.TrimSpace(allowedClientID))
	if err != nil {
		return nil, fmt.Errorf("parse allowed client SPIFFE ID: %w", err)
	}

	return MTLSServerConfig(p.source, id, nextProtos), nil
}

// MTLSClientConfig implements zerotrust.Provider.
func (p *Provider) MTLSClientConfig(targetID string, nextProtos []string) (*tls.Config, error) {
	id, err := spiffeid.FromString(strings.TrimSpace(targetID))
	if err != nil {
		return nil, fmt.Errorf("parse target SPIFFE ID: %w", err)
	}

	return MTLSClientConfig(p.source, id, nextProtos), nil
}

// Close closes the underlying X509Source.
func (p *Provider) Close() error {
	if p.source == nil {
		return nil
	}

	wrapErr := p.source.Close()
	if wrapErr != nil {
		return fmt.Errorf("close: %w", wrapErr)
	}

	return nil
}

// StaticSource is an in-memory X509Source backed by a fixed SVID and bundle set,
// intended for unit tests and local emulators.
type StaticSource struct {
	svid    *x509svid.SVID
	bundles *x509bundle.Set
}

// NewStaticSource constructs an in-memory X509Source from an SVID and bundle.
func NewStaticSource(svid *x509svid.SVID, bundles ...*x509bundle.Bundle) *StaticSource {
	return &StaticSource{
		svid:    svid,
		bundles: x509bundle.NewSet(bundles...),
	}
}

// GetX509SVID returns the static SVID.
func (s *StaticSource) GetX509SVID() (*x509svid.SVID, error) {
	return s.svid, nil
}

// GetX509BundleForTrustDomain returns the trust bundle for the given trust domain.
func (s *StaticSource) GetX509BundleForTrustDomain(td spiffeid.TrustDomain) (*x509bundle.Bundle, error) {
	return s.bundles.GetX509BundleForTrustDomain(td) //nolint:wrapcheck // direct x509bundle.Source adapter
}

// Close is a no-op for StaticSource.
func (s *StaticSource) Close() error {
	return nil
}
