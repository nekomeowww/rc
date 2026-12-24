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
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/spiffe/go-spiffe/v2/bundle/x509bundle"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/spiffe/go-spiffe/v2/svid/x509svid"
)

const defaultFileReloadInterval = 10 * time.Second

// FileX509Source implements X509Source by reading X.509-SVIDs and trust
// bundles from a directory following the SPIFFE Filesystem Delivery standard
// (for example a Kubernetes projected volume backed by PodCertificateRequest
// and ClusterTrustBundle).
type FileX509Source struct {
	dir string

	mu      sync.RWMutex
	svid    *x509svid.SVID
	bundles *x509bundle.Set
	digest  [sha256.Size]byte
	closed  bool

	cancel    context.CancelFunc
	done      chan struct{}
	closeOnce sync.Once
}

var _ X509Source = (*FileX509Source)(nil)

// NewFileX509Source loads the initial X.509-SVID and trust bundles from dir
// and periodically reloads them in the background until Close is called or
// ctx is canceled.
func NewFileX509Source(ctx context.Context, dir string) (*FileX509Source, error) {
	return newFileX509Source(ctx, dir, defaultFileReloadInterval)
}

func newFileX509Source(ctx context.Context, dir string, reloadInterval time.Duration) (*FileX509Source, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, errors.New("SPIFFE credential directory is required")
	}

	if reloadInterval <= 0 {
		reloadInterval = defaultFileReloadInterval
	}

	snapshot, err := readCredentialDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read SPIFFE credential directory %q: %w", dir, err)
	}

	svid, bundles, err := parseCredentialSnapshot(snapshot)
	if err != nil {
		return nil, fmt.Errorf("parse SPIFFE credentials in %q: %w", dir, err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	src := &FileX509Source{
		dir:     dir,
		svid:    svid,
		bundles: bundles,
		digest:  snapshot.digest,
		cancel:  cancel,
		done:    make(chan struct{}),
	}

	go src.reloadLoop(runCtx, reloadInterval)

	return src, nil
}

// GetX509SVID returns the most recently loaded X.509-SVID.
func (s *FileX509Source) GetX509SVID() (*x509svid.SVID, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.closed {
		return nil, errors.New("file X509Source is closed")
	}

	return s.svid, nil
}

// GetX509BundleForTrustDomain returns the trust bundle for the given trust domain.
func (s *FileX509Source) GetX509BundleForTrustDomain(td spiffeid.TrustDomain) (*x509bundle.Bundle, error) {
	s.mu.RLock()
	closed := s.closed
	bundles := s.bundles
	s.mu.RUnlock()

	if closed {
		return nil, errors.New("file X509Source is closed")
	}

	return bundles.GetX509BundleForTrustDomain(td) //nolint:wrapcheck // direct x509bundle.Source adapter
}

// Close stops background reloading and marks the source closed.
func (s *FileX509Source) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()

		s.cancel()
		<-s.done
	})

	return nil
}

func (s *FileX509Source) reloadLoop(ctx context.Context, interval time.Duration) {
	defer close(s.done)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = s.reload()
		}
	}
}

func (s *FileX509Source) reload() error {
	snapshot, err := readCredentialDir(s.dir)
	if err != nil {
		return err
	}

	s.mu.RLock()
	unchanged := s.closed || snapshot.digest == s.digest
	s.mu.RUnlock()

	if unchanged {
		return nil
	}

	svid, bundles, err := parseCredentialSnapshot(snapshot)
	if err != nil {
		return err
	}

	s.mu.Lock()
	if !s.closed {
		s.svid = svid
		s.bundles = bundles
		s.digest = snapshot.digest
	}
	s.mu.Unlock()

	return nil
}

type trustBundleFile struct {
	trustDomain string
	data        []byte
}

type credentialSnapshot struct {
	credentialBundle []byte
	trustBundles     []trustBundleFile
	digest           [sha256.Size]byte
}

func readCredentialDir(dir string) (credentialSnapshot, error) {
	credPath := filepath.Join(dir, CredentialBundleFile)

	credData, err := os.ReadFile(credPath)
	if err != nil {
		return credentialSnapshot{}, fmt.Errorf("read %s: %w", CredentialBundleFile, err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return credentialSnapshot{}, fmt.Errorf("list directory: %w", err)
	}

	hasher := sha256.New()
	_, _ = hasher.Write([]byte("cred\x00"))
	_, _ = hasher.Write(credData)

	var trustBundles []trustBundleFile

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}

		name := entry.Name()
		if !strings.HasSuffix(name, TrustBundleFileSuffix) {
			continue
		}

		tdName := strings.TrimSuffix(name, TrustBundleFileSuffix)
		if tdName == "" {
			continue
		}

		data, readErr := os.ReadFile(filepath.Join(dir, name))
		if readErr != nil {
			return credentialSnapshot{}, fmt.Errorf("read %s: %w", name, readErr)
		}

		_, _ = hasher.Write([]byte("\x00bundle\x00"))
		_, _ = hasher.Write([]byte(tdName))
		_, _ = hasher.Write([]byte("\x00"))
		_, _ = hasher.Write(data)

		trustBundles = append(trustBundles, trustBundleFile{
			trustDomain: tdName,
			data:        data,
		})
	}

	if len(trustBundles) == 0 {
		return credentialSnapshot{}, errors.New("no *" + TrustBundleFileSuffix + " trust bundle files found")
	}

	var digest [sha256.Size]byte
	copy(digest[:], hasher.Sum(nil))

	return credentialSnapshot{
		credentialBundle: credData,
		trustBundles:     trustBundles,
		digest:           digest,
	}, nil
}

func parseCredentialSnapshot(snapshot credentialSnapshot) (*x509svid.SVID, *x509bundle.Set, error) {
	svid, err := parseCredentialBundlePEM(snapshot.credentialBundle)
	if err != nil {
		return nil, nil, fmt.Errorf("parse %s: %w", CredentialBundleFile, err)
	}

	bundles := make([]*x509bundle.Bundle, 0, len(snapshot.trustBundles))

	for _, bundleFile := range snapshot.trustBundles {
		td, tdErr := spiffeid.TrustDomainFromString(bundleFile.trustDomain)
		if tdErr != nil {
			return nil, nil, fmt.Errorf("parse trust domain %q: %w", bundleFile.trustDomain, tdErr)
		}

		bundle, parseErr := x509bundle.Parse(td, bundleFile.data)
		if parseErr != nil {
			return nil, nil, fmt.Errorf("parse trust bundle for %q: %w", bundleFile.trustDomain, parseErr)
		}

		bundles = append(bundles, bundle)
	}

	return svid, x509bundle.NewSet(bundles...), nil
}

func parseCredentialBundlePEM(data []byte) (*x509svid.SVID, error) {
	var (
		certPEM []byte
		keyPEM  []byte
	)

	rest := data
	for len(rest) > 0 {
		var block *pem.Block

		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}

		switch block.Type {
		case "CERTIFICATE":
			certPEM = append(certPEM, pem.EncodeToMemory(block)...)
		case "PRIVATE KEY":
			if len(keyPEM) > 0 {
				return nil, errors.New("credential bundle contains multiple private keys")
			}

			keyPEM = pem.EncodeToMemory(block)
		case "EC PRIVATE KEY", "RSA PRIVATE KEY":
			if len(keyPEM) > 0 {
				return nil, errors.New("credential bundle contains multiple private keys")
			}

			converted, convErr := normalizePrivateKeyToPKCS8PEM(block)
			if convErr != nil {
				return nil, convErr
			}

			keyPEM = converted
		}
	}

	if len(certPEM) == 0 {
		return nil, errors.New("no CERTIFICATE PEM blocks found in credential bundle")
	}

	if len(keyPEM) == 0 {
		return nil, errors.New("no PRIVATE KEY PEM block found in credential bundle")
	}

	svid, err := x509svid.Parse(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("parse X509-SVID: %w", err)
	}

	return svid, nil
}

func normalizePrivateKeyToPKCS8PEM(block *pem.Block) ([]byte, error) {
	var (
		key any
		err error
	)

	switch block.Type {
	case "EC PRIVATE KEY":
		key, err = x509.ParseECPrivateKey(block.Bytes)
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	default:
		return nil, fmt.Errorf("unsupported private key PEM block %q", block.Type)
	}

	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", block.Type, err)
	}

	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("marshal PKCS#8 private key: %w", err)
	}

	return pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: der,
	}), nil
}
