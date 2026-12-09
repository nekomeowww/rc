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
	"fmt"
	"slices"

	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/spiffe/go-spiffe/v2/spiffetls/tlsconfig"
)

var defaultALPNProtos = []string{
	"h2",
	"http/1.1",
}

// MTLSServerConfig builds a TLS 1.3 mTLS server config backed by a live SPIFFE
// X509Source that only accepts clients presenting allowedClientID.
// When nextProtos has exactly one protocol (for example rc-ssh-v1), the
// handshake also rejects peers that fail to negotiate that exact ALPN.
func MTLSServerConfig(src X509Source, allowedClientID spiffeid.ID, nextProtos []string) *tls.Config {
	protos := slices.Clone(nextProtos)
	if len(protos) == 0 {
		protos = slices.Clone(defaultALPNProtos)
	}

	cfg := tlsconfig.MTLSServerConfig(src, src, tlsconfig.AuthorizeID(allowedClientID))
	cfg.MinVersion = tls.VersionTLS13
	cfg.NextProtos = protos

	if len(protos) == 1 {
		requiredProto := protos[0]
		prevVerify := cfg.VerifyConnection
		cfg.VerifyConnection = func(state tls.ConnectionState) error {
			if prevVerify != nil {
				err := prevVerify(state)
				if err != nil {
					return err
				}
			}

			if state.NegotiatedProtocol != requiredProto {
				return fmt.Errorf("unexpected TLS ALPN protocol %q (want %q)", state.NegotiatedProtocol, requiredProto)
			}

			return nil
		}
	}

	return cfg
}

// MTLSClientConfig builds a TLS 1.3 mTLS client config backed by a live SPIFFE
// X509Source that verifies the peer presents targetID.
func MTLSClientConfig(src X509Source, targetID spiffeid.ID, nextProtos []string) *tls.Config {
	protos := slices.Clone(nextProtos)
	if len(protos) == 0 {
		protos = slices.Clone(defaultALPNProtos)
	}

	cfg := tlsconfig.MTLSClientConfig(src, src, tlsconfig.AuthorizeID(targetID))
	cfg.MinVersion = tls.VersionTLS13
	cfg.NextProtos = protos

	return cfg
}
