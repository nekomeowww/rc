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

package main

import "github.com/spf13/pflag"

// DataPlaneOptions configures SPIFFE/SPIRE mTLS for the Workspace Data Plane.
type DataPlaneOptions struct {
	GatewaySPIFFEID      string
	SPIFFESocketDir      string
	PodCertificateSigner string
}

// AddFlags binds the --data-plane-* flags onto fs.
func (o *DataPlaneOptions) AddFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.GatewaySPIFFEID, "data-plane-gateway-spiffe-id", "",
		"SPIFFE ID of the Data Plane Gateway (for example spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway). "+
			"Required when any Workspace enables spec.dataPlane.")
	fs.StringVar(&o.SPIFFESocketDir, "data-plane-spiffe-socket-dir", "",
		"Mount directory for the SPIFFE credential volume inside Workspace Pods (defaults to /spiffe-workload-api).")
	fs.StringVar(&o.PodCertificateSigner, "data-plane-pod-certificate-signer", "",
		"Optional Kubernetes PodCertificateRequest / ClusterTrustBundle signer name (for example spiffe.io/spire) "+
			"to deliver SPIFFE credentials via projected volumes instead of csi.spiffe.io.")
}
