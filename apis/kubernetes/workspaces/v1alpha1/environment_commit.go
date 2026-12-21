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

import "github.com/nekomeowww/rc/apis/kubernetes/metadata"

// The ConfigMaps that carry an EnvSpec through the API. `rcctl env commit`
// writes the reviewed EnvSpec of a Draft and its derived activation to the
// pending commit ConfigMap before it increments spec.commit; the controller
// copies them into the revision's ConfigMap while it promotes the Draft.
const (
	// EnvironmentLabel names the WorkspaceEnvironment that a pending commit
	// or revision ConfigMap belongs to.
	EnvironmentLabel = metadata.LabelEnvironment
	// EnvironmentEnvSpecKey holds the EnvSpec as YAML.
	EnvironmentEnvSpecKey = "envspec.yaml"
	// EnvironmentActivationKey holds the derived EnvironmentActivation as
	// JSON.
	EnvironmentActivationKey = "activation.json"
	// environmentPendingCommitSuffix ends the name of the pending commit
	// ConfigMap of an environment.
	environmentPendingCommitSuffix = "-pending-commit"
)

// EnvironmentPendingCommitName returns the name of the ConfigMap that holds
// the reviewed EnvSpec for the next commit of the environment named
// environment.
func EnvironmentPendingCommitName(environment string) string {
	return environment + environmentPendingCommitSuffix
}
