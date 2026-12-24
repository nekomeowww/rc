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

// Package podmanifest holds the constants the manager writes into rc runtime
// Pods and rc-kube reads inside them: ports, paths, and subcommand names that
// both sides must agree on. It holds constants only.
package podmanifest

// DefaultInternalLifecyclePort is the dedicated controller-only internal
// gRPC port served by rc-kube inside Device Pods. It is never advertised in
// Device.status.endpoints or exposed via the Workspace-facing Service.
const DefaultInternalLifecyclePort = 44774
