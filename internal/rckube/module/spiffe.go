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

package module

import (
	"context"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)

// newSPIFFESocketCheck confirms SPIFFE CSI delivery: the Workload API socket
// that the SPIFFE CSI driver mounts exists in dir. It does not dial the
// socket.
//
// Reference: https://github.com/spiffe/spiffe-csi/blob/v0.2.7/README.md
func newSPIFFESocketCheck(dir, file string) func(context.Context, *Host) (Facts, error) {
	return func(_ context.Context, host *Host) (Facts, error) {
		socket := path.Join(dir, file)
		facts := Facts{Attributes: map[string]string{"socket": socket}}

		_, err := requireNode(host, socket, NodeTypeSocket)

		return facts, err
	}
}

// newSPIFFEPodCertificateCheck confirms PodCertificate delivery: the
// credential bundle and at least one trust bundle of SPIFFE Filesystem
// Delivery exist in dir, and the credential bundle is not empty. It records
// file names only, never their contents.
func newSPIFFEPodCertificateCheck(dir string) func(context.Context, *Host) (Facts, error) {
	return func(_ context.Context, host *Host) (Facts, error) {
		facts := Facts{Attributes: map[string]string{"directory": dir}}

		credential := path.Join(dir, providerspiffe.CredentialBundleFile)

		node, err := requireNode(host, credential, NodeTypeRegular)
		if err != nil {
			return facts, err
		}

		if node.Size == 0 {
			return facts, missing(credential + " is empty")
		}

		entries, err := os.ReadDir(host.path(dir))
		if err != nil {
			return facts, fmt.Errorf("read %s: %w", dir, err)
		}

		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), providerspiffe.TrustBundleFileSuffix) {
				facts.Flags = append(facts.Flags, entry.Name())
			}
		}

		slices.Sort(facts.Flags)

		if len(facts.Flags) == 0 {
			return facts, missing("no *" + providerspiffe.TrustBundleFileSuffix + " trust bundle in " + dir)
		}

		return facts, nil
	}
}
