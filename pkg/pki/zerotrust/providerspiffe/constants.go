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

// Package providerspiffe implements pkg/pki/zerotrust backed by SPIFFE/SPIRE
// X.509-SVIDs and the SPIFFE Workload API.
package providerspiffe

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/spiffe/go-spiffe/v2/spiffeid"
)

const (
	// CSIDriverName is the SPIFFE CSI driver name mounted into Pods.
	CSIDriverName = "csi.spiffe.io"
	// DefaultSocketDir is the default mount path for the SPIFFE CSI volume,
	// matching the official spiffe/spire hardened Helm chart.
	DefaultSocketDir = "/spiffe-workload-api"
	// DefaultSocketFile is the default Workload API Unix socket filename.
	DefaultSocketFile = "spire-agent.sock"
	// DefaultSocketAddr is the default Workload API socket endpoint URI.
	DefaultSocketAddr = "unix://" + DefaultSocketDir + "/" + DefaultSocketFile
	// CredentialBundleFile is the SPIFFE Filesystem Delivery filename containing
	// the PEM-encoded X.509-SVID certificate chain and private key.
	CredentialBundleFile = "credential-bundle.private-key.x509.pem"
	// TrustBundleFileSuffix is the SPIFFE Filesystem Delivery filename suffix for
	// trust domain X.509 CA bundles (<trust-domain>.spiffe-trust-bundle.x509.pem).
	TrustBundleFileSuffix = ".spiffe-trust-bundle.x509.pem"
)

// SocketAddr returns the unix:// URI for the given socket directory and filename.
func SocketAddr(dir, file string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		dir = DefaultSocketDir
	}

	file = strings.TrimSpace(file)
	if file == "" {
		file = DefaultSocketFile
	}

	return "unix://" + path.Join(dir, file)
}

// WorkspaceID returns the canonical SPIFFE ID for a Workspace runtime Pod:
// spiffe://<trust-domain>/ns/<namespace>/ws/<name>.
func WorkspaceID(td spiffeid.TrustDomain, namespace, name string) (spiffeid.ID, error) {
	if td.IsZero() {
		return spiffeid.ID{}, errors.New("spiffe trust domain is empty")
	}

	id, err := spiffeid.FromSegments(td, "ns", namespace, "ws", name)
	if err != nil {
		return spiffeid.ID{}, fmt.Errorf("build workspace SPIFFE ID (%s/%s): %w", namespace, name, err)
	}

	return id, nil
}
