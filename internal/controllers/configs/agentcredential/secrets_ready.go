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

package agentcredentialctrl

import (
	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/configs/secretsready"
	configobj "github.com/nekomeowww/rc/internal/objects/configs"
)

// secretsReadyPhase owns SecretsReady. It observes the referenced Secrets in
// the cache and labels the ones without the rc cache label.
var secretsReadyPhase = secretsready.Phase[*configsv1alpha1.AgentCredential]()

func secretRefs(c *configsv1alpha1.AgentCredential) []configsv1alpha1.SecretKeyReference {
	return configobj.AgentCredentialSecretRefs(c.Spec)
}

func secretNames(c *configsv1alpha1.AgentCredential) []string {
	return configobj.SecretNames(secretRefs(c))
}
