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

package v1alpha1

// EnvironmentScope selects where a WorkspaceEnvironment keeps its writes and
// how a Workspace mounts it.
// +kubebuilder:validation:Enum=Home;Prefix
type EnvironmentScope string

const (
	// EnvironmentScopeHome provides a Workspace's runner image and home. A
	// Workspace has at most one Home environment.
	EnvironmentScopeHome EnvironmentScope = "Home"
	// EnvironmentScopePrefix keeps every write under /opt/rc/envs/<name>, so a
	// Workspace can mount several Prefix environments next to its home.
	EnvironmentScopePrefix EnvironmentScope = "Prefix"
)

// Valid reports whether s is one of the scopes the API accepts.
func (s EnvironmentScope) Valid() bool {
	return s == EnvironmentScopeHome || s == EnvironmentScopePrefix
}
