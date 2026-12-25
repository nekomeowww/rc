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
// Package devicectrl reconciles Devices: it resolves the DeviceDefinition and
// the Device's runtime through the shared RuntimeDefinition resolver, claims
// or creates the state PVC and the Device Pod, drives the guest through the
// in-Pod lifecycle service, publishes the endpoints, and attaches the Device
// to Workspaces.
//
// Start reading at the phase table in controller.go. Each reconcile runs the
// phases from top to bottom.
//
// A new Device reads its DeviceDefinition, plans its runtime, writes its
// access tokens, and claims a warm pool Pod or creates a state PVC. It then
// starts the Device Pod and boots the guest. Pause pauses the guest in the
// running Pod. Suspend stops the guest and deletes the Pod but keeps the
// state PVC. Delete runs the finalizer, which removes the Device from every
// Workspace it was attached to.
//
// Files are named by mechanism, then part. The standard files are:
//
//   - controller.go: the reconciler, conditions, phase table, and setup
//   - pass.go: the state one pass shares between phases
//   - watches.go: field indexes, watch mappers, and predicates
//   - finalizer.go: deletion cleanup
//
// The mechanism files and the phases they hold:
//
//   - runtime_device_definition.go: DefinitionResolved
//   - runtime_definition.go: RuntimeResolved
//   - runtime_pod.go: RuntimeReady
//   - runtime_update.go: Outdated
//   - access_tokens.go: Credentials
//   - storage_state.go: StorageReady
//   - endpoint_service.go: EndpointsReady
//   - workspace_attachments.go: WorkspaceAttachments
//
// See "Devices" in docs/TERMS_AND_CONCEPTS.md.
package devicectrl
