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

package actorctrl

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/yaml"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyobj "github.com/nekomeowww/rc/internal/objects/workspaces/needy"
)

func TestActorStartsARunOnItsOwnRunner(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	harness.reconcile()

	actor := harness.actor()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseRunning, actor.Status.Phase)
	assert.Equal(t, testRunID, actor.Status.RunID)
	assert.Equal(t, testActorRunner, actor.Status.RunnerName)
	assert.Equal(t, []string{testActorRunner}, harness.daemon.minted)

	require.Len(t, harness.daemon.created, 1)
	created := harness.daemon.created[0]
	assert.True(t, created.Terminal)
	assert.Equal(t, "actor:"+testActorName, created.ProfileName)
	assert.True(t, strings.HasPrefix(created.Name, testActorName+"-"))

	var profile map[string]any

	require.NoError(t, yaml.Unmarshal([]byte(created.ProfileYAML), &profile))
	assert.Equal(t, testActorRunner, profile["actor"].(map[string]any)["runner"])
	assert.Equal(t, "ws-"+testExecutorName, profile["executors"].(map[string]any)["ws"].(map[string]any)["runner"])

	var credential corev1.Secret

	require.NoError(t, harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: testActorName + "-needy-runner"}, &credential))
	assert.Equal(t, harness.daemon.credentials[testActorRunner], string(credential.Data[needyobj.CredentialKey]))
	assert.Equal(t, testActorName, credential.OwnerReferences[0].Name)

	spec := harness.pod().Spec
	assert.Equal(t, corev1.RestartPolicyNever, spec.RestartPolicy)
	assert.False(t, *spec.AutomountServiceAccountToken)
	assert.Equal(t, []int64{testKVMGroup}, spec.SecurityContext.SupplementalGroups)
	assert.Equal(t, map[string]string{testKVMResource: testTrueValue}, spec.NodeSelector)
	assert.Len(t, spec.Tolerations, 1)
	assert.Equal(t, int64((time.Hour + needyobj.ActorStartGrace).Seconds()), *spec.ActiveDeadlineSeconds)
	container := spec.Containers[0]
	assert.Equal(t, testNeedyImage, container.Image)
	assert.Equal(t, resource.MustParse("1"), container.Resources.Limits[testKVMResource])
	command := strings.Join(container.Command, " ")
	assert.Contains(t, command, "--roles actor --ephemeral")
	assert.Contains(t, command, "--gateway tcp://needy-daemon."+testNamespace+".svc:7401")
}

func TestActorDoesNotCreateASecondRunAfterACrash(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	harness.reconcile()

	// The status update after CreateRun was lost.
	actor := harness.actor()
	actor.Status.RunID = ""
	actor.Status.Phase = workspacesv1alpha1.ActorPhaseStarting
	require.NoError(t, harness.client.Status().Update(context.Background(), actor))
	harness.reconcile()

	assert.Len(t, harness.daemon.created, 1)
	assert.Equal(t, []string{testActorRunner}, harness.daemon.minted)
	assert.Equal(t, testRunID, harness.actor().Status.RunID)
}

func TestActorResolvesLiteralAndSecretEnv(t *testing.T) {
	t.Parallel()

	apiKeySecret := &corev1.Secret{
		Name:      "llm-keys",
		Namespace: testNamespace,
		Data: map[string][]byte{
			"anthropic": []byte("sk-ant-secret-123"),
		},
	}

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon(), apiKeySecret)
	actor := harness.actor()
	actor.Spec.Profile.Inline = "extends: builtin:opencode\nactor:\n  env:\n    PROFILE_VAR: from-profile\ncommands:\n  - { match: \"**\", to: ws }\n"
	optionalTrue := true
	actor.Spec.Env = []corev1.EnvVar{
		{Name: "PLAIN_VAR", Value: "hello"},
		{
			Name: "ANTHROPIC_API_KEY",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					Name: "llm-keys",
					Key:  "anthropic",
				},
			},
		},
		{
			Name: "OPTIONAL_VAR",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					Name:     "missing-optional",
					Key:      "nope",
					Optional: &optionalTrue,
				},
			},
		},
	}
	require.NoError(t, harness.client.Update(context.Background(), actor))

	harness.reconcile()

	require.Len(t, harness.daemon.created, 1)

	var profile map[string]any

	require.NoError(t, yaml.Unmarshal([]byte(harness.daemon.created[0].ProfileYAML), &profile))
	actorEnv := profile["actor"].(map[string]any)["env"].(map[string]any)
	assert.Equal(t, "from-profile", actorEnv["PROFILE_VAR"])
	assert.Equal(t, "hello", actorEnv["PLAIN_VAR"])
	assert.Equal(t, "sk-ant-secret-123", actorEnv["ANTHROPIC_API_KEY"])
	assert.NotContains(t, actorEnv, "OPTIONAL_VAR")

	// Secret value must never be persisted on the Actor CR itself.
	stored := harness.actor()
	for _, envVar := range stored.Spec.Env {
		assert.NotEqual(t, "sk-ant-secret-123", envVar.Value)
	}
}

func TestActorFailsWhenRequiredEnvSecretIsMissing(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	actor := harness.actor()
	actor.Spec.Env = []corev1.EnvVar{
		{
			Name: "MISSING_SECRET",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					Name: "does-not-exist",
					Key:  "token",
				},
			},
		},
	}
	require.NoError(t, harness.client.Update(context.Background(), actor))

	harness.reconcile()

	updated := harness.actor()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseFailed, updated.Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonInvalidProfile, readyReason(updated))
	assert.Empty(t, harness.daemon.created)
}
