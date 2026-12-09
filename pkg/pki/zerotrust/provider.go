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

// Package zerotrust defines provider-agnostic workload identity mTLS
// abstractions and shared external TLS reload helpers.
package zerotrust

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"slices"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/certwatcher"
)

// Provider issues TLS 1.3 mTLS server and client configurations backed by a
// zero-trust workload identity provider (for example SPIFFE/SPIRE).
type Provider interface {
	io.Closer
	// MTLSServerConfig builds a server TLS config that only accepts peers
	// authenticated as allowedClientID.
	MTLSServerConfig(allowedClientID string, nextProtos []string) (*tls.Config, error)
	// MTLSClientConfig builds a client TLS config that verifies the peer
	// presents targetID.
	MTLSClientConfig(targetID string, nextProtos []string) (*tls.Config, error)
}

// ReloadingExternalServerTLSConfig loads an external-facing TLS certificate and
// private key (for example Cloudflare Origin Cert or cert-manager Secret) and
// hot-reloads them via controller-runtime's certwatcher whenever files rotate.
func ReloadingExternalServerTLSConfig(
	ctx context.Context,
	certFile, keyFile string,
	nextProtos []string,
) (*tls.Config, error) {
	if certFile == "" || keyFile == "" {
		return nil, errors.New("both external TLS cert file and key file are required")
	}

	watcher, err := certwatcher.New(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("create external TLS certwatcher: %w", err)
	}

	go func() {
		startErr := watcher.Start(ctx)
		if startErr != nil && !errors.Is(startErr, context.Canceled) {
			ctrl.Log.WithName("data-plane-tls").Error(startErr, "External TLS certwatcher stopped", "certFile", certFile)
		}
	}()

	cfg := &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: watcher.GetCertificate,
	}
	if len(nextProtos) > 0 {
		cfg.NextProtos = slices.Clone(nextProtos)
	}

	return cfg, nil
}
