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

package workspacectrl

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/datad/gateway"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/dataplanesecrets"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
)

func TestValidateWorkspacePodMetadata(t *testing.T) {
	t.Parallel()

	for _, scenario := range []struct {
		name     string
		metadata *workspacesv1alpha1.WorkspacePodMetadata
		reason   string
	}{
		{
			name: "omitted",
		},
		{
			name: "valid labels and annotations",
			metadata: &workspacesv1alpha1.WorkspacePodMetadata{
				Labels:      map[string]string{testTenantLabel: testTenantA},
				Annotations: map[string]string{testDoNotDisrupt: testTrueValue},
			},
		},
		{
			name: "label managed by rc",
			metadata: &workspacesv1alpha1.WorkspacePodMetadata{
				Labels: map[string]string{workspaceobj.WorkspaceManagedByLabel: testForgedValue},
			},
			reason: workspaceobj.ReasonReservedPodMetadataKey,
		},
		{
			name: "annotation managed by rc",
			metadata: &workspacesv1alpha1.WorkspacePodMetadata{
				Annotations: map[string]string{workspaceobj.WorkspacePlanFingerprintAnnotation: testForgedValue},
			},
			reason: workspaceobj.ReasonReservedPodMetadataKey,
		},
		{
			name: "bare rc domain",
			metadata: &workspacesv1alpha1.WorkspacePodMetadata{
				Labels: map[string]string{"rc.ayaka.io/repository": testForgedValue},
			},
			reason: workspaceobj.ReasonReservedPodMetadataKey,
		},
		{
			name: "invalid label value",
			metadata: &workspacesv1alpha1.WorkspacePodMetadata{
				Labels: map[string]string{testTenantLabel: "team a"},
			},
			reason: workspaceobj.ReasonInvalidPodMetadata,
		},
		{
			name: "invalid annotation key",
			metadata: &workspacesv1alpha1.WorkspacePodMetadata{
				Annotations: map[string]string{"not a key": "value"},
			},
			reason: workspaceobj.ReasonInvalidPodMetadata,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()

			reason, message := workspaceobj.ValidateWorkspacePodMetadata(scenario.metadata)
			assert.Equal(t, scenario.reason, reason, message)
		})
	}
}

func TestApplyWorkspacePodMetadata(t *testing.T) {
	t.Parallel()

	t.Run("keeps managed keys and removes stale keys", func(t *testing.T) {
		t.Parallel()
		assertions := assert.New(t)
		pod := &corev1.Pod{
			Labels: map[string]string{
				workspaceobj.WorkspaceManagedByLabel: testWorkspaceName,
			},
			Annotations: map[string]string{
				workspaceobj.WorkspacePlanFingerprintAnnotation: "topology",
				testForeignAnnotation:                           "keep",
			}}

		changed := workspaceobj.ApplyWorkspacePodMetadata(pod, &workspacesv1alpha1.WorkspacePodMetadata{
			Labels: map[string]string{
				testTenantLabel:                      testTenantA,
				workspaceobj.WorkspaceManagedByLabel: testForgedValue,
			},
			Annotations: map[string]string{
				testDoNotDisrupt: testTrueValue,
				workspaceobj.WorkspacePlanFingerprintAnnotation: testForgedValue,
			},
		})

		assertions.True(changed, "apply new keys")
		assertions.Equal(testWorkspaceName, pod.Labels[workspaceobj.WorkspaceManagedByLabel], "rc label wins over a reserved user key")
		assertions.Equal("topology", pod.Annotations[workspaceobj.WorkspacePlanFingerprintAnnotation], "rc annotation wins over a reserved user key")
		assertions.Equal(testTenantA, pod.Labels[testTenantLabel])
		assertions.Equal(testTrueValue, pod.Annotations[testDoNotDisrupt])
		assertions.JSONEq(`{"labels":["example.com/tenant"],"annotations":["karpenter.sh/do-not-disrupt"]}`, pod.Annotations[workspaceobj.WorkspacePodMetadataAnnotation], "record only the applied user keys")
		assertions.False(workspaceobj.ApplyWorkspacePodMetadata(pod, &workspacesv1alpha1.WorkspacePodMetadata{
			Labels:      map[string]string{testTenantLabel: testTenantA},
			Annotations: map[string]string{testDoNotDisrupt: testTrueValue},
		}), "an unchanged spec does not change the Pod")

		changed = workspaceobj.ApplyWorkspacePodMetadata(pod, &workspacesv1alpha1.WorkspacePodMetadata{
			Annotations: map[string]string{testCostCenter: "42"},
		})

		assertions.True(changed, "remove keys that are no longer requested")
		assertions.NotContains(pod.Labels, testTenantLabel)
		assertions.NotContains(pod.Annotations, testDoNotDisrupt)
		assertions.Equal("42", pod.Annotations[testCostCenter])
		assertions.Equal("keep", pod.Annotations[testForeignAnnotation], "keep keys that rc did not apply")
		assertions.Equal(testWorkspaceName, pod.Labels[workspaceobj.WorkspaceManagedByLabel])

		assertions.True(workspaceobj.ApplyWorkspacePodMetadata(pod, nil), "clearing podMetadata removes the applied keys")
		assertions.NotContains(pod.Annotations, testCostCenter)
		assertions.NotContains(pod.Annotations, workspaceobj.WorkspacePodMetadataAnnotation, "drop the record when nothing is applied")
		assertions.Equal("keep", pod.Annotations[testForeignAnnotation])
	})
}

func TestWorkspacePodMetadata(t *testing.T) {
	t.Parallel()

	t.Run("keeps the plan fingerprint with priority class support", func(t *testing.T) {
		t.Parallel()

		workspace := &workspacesv1alpha1.Workspace{}
		resolved := &workspaceobj.ResolvedWorkspace{Runtime: testRCPlatform(t), Image: testRunnerImage}

		baseHash, err := workspaceobj.ComputePlanFingerprint(workspace, resolved)
		require.NoError(t, err)
		// Adding priorityClassName kept the hash of existing Pods, so that
		// upgrade did not replace them. Injecting rc-kube changed it once.
		assert.Equal(t, testLinuxPlanFingerprint, baseHash)

		workspace.Spec.PodMetadata = &workspacesv1alpha1.WorkspacePodMetadata{Labels: map[string]string{testTenantLabel: testTenantA}}
		metadataHash, err := workspaceobj.ComputePlanFingerprint(workspace, resolved)
		require.NoError(t, err)
		assert.Equal(t, baseHash, metadataHash, "metadata is updated in place and is not part of the plan")

		workspace.Spec.PriorityClassName = testPriorityClass
		priorityHash, err := workspaceobj.ComputePlanFingerprint(workspace, resolved)
		require.NoError(t, err)
		assert.NotEqual(t, baseHash, priorityHash, "priority is immutable on a Pod and changes the plan")
	})

	t.Run("patches the runtime in place", func(t *testing.T) {
		t.Parallel()
		assertions := assert.New(t)
		requirements := require.New(t)
		ctx := context.Background()
		fixture := newPodMetadataFixture(t, workspacesv1alpha1.WorkspaceSpec{
			PodMetadata: &workspacesv1alpha1.WorkspacePodMetadata{
				Labels:      map[string]string{testTenantLabel: testTenantA},
				Annotations: map[string]string{testDoNotDisrupt: testTrueValue},
			},
		})

		fixture.reconcile(t)

		pod := new(corev1.Pod)
		requirements.NoError(fixture.client.Get(ctx, fixture.key, pod), "create the runtime Pod")
		assertions.Equal(testTenantA, pod.Labels[testTenantLabel], "apply user labels at creation")
		assertions.Equal(testTrueValue, pod.Annotations[testDoNotDisrupt], "apply user annotations at creation")
		assertions.Equal(fixture.workspace.Name, pod.Labels[workspaceobj.WorkspaceManagedByLabel], "keep the rc label")
		fingerprint := pod.Annotations[workspaceobj.WorkspacePlanFingerprintAnnotation]
		requirements.NotEmpty(fingerprint)

		pod.Annotations[testForeignAnnotation] = "keep"
		requirements.NoError(fixture.client.Update(ctx, pod), "simulate another controller annotating the Pod")

		fixture.updateSpec(t, func(spec *workspacesv1alpha1.WorkspaceSpec) {
			spec.PodMetadata = &workspacesv1alpha1.WorkspacePodMetadata{
				Labels:      map[string]string{testTenantLabel: "team-b"},
				Annotations: map[string]string{testCostCenter: "42"},
			}
		})
		fixture.reconcile(t)

		updated := new(corev1.Pod)
		requirements.NoError(fixture.client.Get(ctx, fixture.key, updated), "keep the runtime Pod")
		assertions.Zero(fixture.podDeletes.Load(), "a metadata change never deletes the runtime Pod")
		assertions.Equal(fingerprint, updated.Annotations[workspaceobj.WorkspacePlanFingerprintAnnotation], "a metadata change keeps the plan fingerprint")
		assertions.Equal("team-b", updated.Labels[testTenantLabel], "update a label in place")
		assertions.Equal("42", updated.Annotations[testCostCenter], "add an annotation in place")
		assertions.NotContains(updated.Annotations, testDoNotDisrupt, "remove an annotation dropped from the spec")
		assertions.Equal("keep", updated.Annotations[testForeignAnnotation], "keep annotations rc did not apply")
		assertions.Equal(fixture.workspace.Name, updated.Labels[workspaceobj.WorkspaceManagedByLabel])
		assertions.Equal(workspaceobj.ReasonStarting, fixture.readyReason(t))
	})

	t.Run("rolls an idle runtime on a priority class change", func(t *testing.T) {
		t.Parallel()
		assertions := assert.New(t)
		requirements := require.New(t)
		ctx := context.Background()
		fixture := newPodMetadataFixture(t, workspacesv1alpha1.WorkspaceSpec{})

		fixture.reconcile(t)

		pod := new(corev1.Pod)
		requirements.NoError(fixture.client.Get(ctx, fixture.key, pod), "create the runtime Pod")
		assertions.Empty(pod.Spec.PriorityClassName)
		process := &workspacesv1alpha1.WorkspaceExec{
			Name: "priority-roll", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: fixture.workspace.Name,
				},
				Command: []string{testTrueValue},
			},
			Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning},
		}
		requirements.NoError(fixture.client.Create(ctx, process))
		requirements.NoError(fixture.client.Status().Update(ctx, process))

		fixture.updateSpec(t, func(spec *workspacesv1alpha1.WorkspaceSpec) {
			spec.PriorityClassName = testPriorityClass
			spec.PodMetadata = &workspacesv1alpha1.WorkspacePodMetadata{
				Labels: map[string]string{testTenantLabel: testTenantA},
			}
		})
		fixture.reconcile(t)

		blocked := new(corev1.Pod)
		requirements.NoError(fixture.client.Get(ctx, fixture.key, blocked), "keep a runtime Pod with active executions")
		assertions.Zero(fixture.podDeletes.Load(), "never restart a runtime Pod with active executions")
		assertions.Equal(workspacesv1alpha1.WorkspaceReasonPlanChangePending, fixture.outdatedReason(t), "report the waiting priority change")
		assertions.Empty(blocked.Spec.PriorityClassName)
		assertions.Equal(testTenantA, blocked.Labels[testTenantLabel], "metadata still updates while the roll waits")

		requirements.NoError(fixture.client.Delete(ctx, process), "finish the active execution")
		fixture.reconcile(t)
		assertions.True(apierrors.IsNotFound(fixture.client.Get(ctx, fixture.key, new(corev1.Pod))), "replace the idle runtime Pod")
		assertions.Equal(int32(1), fixture.podDeletes.Load())
		assertions.Equal("Replacing", fixture.readyReason(t))

		fixture.reconcile(t)

		replacement := new(corev1.Pod)
		requirements.NoError(fixture.client.Get(ctx, fixture.key, replacement), "create the replacement runtime Pod")
		assertions.Equal(testPriorityClass, replacement.Spec.PriorityClassName, "the replacement uses the new PriorityClass")
		assertions.Equal(testTenantA, replacement.Labels[testTenantLabel])
	})

	t.Run("rejects reserved keys before creating the runtime", func(t *testing.T) {
		t.Parallel()
		fixture := newPodMetadataFixture(t, workspacesv1alpha1.WorkspaceSpec{
			PodMetadata: &workspacesv1alpha1.WorkspacePodMetadata{
				Annotations: map[string]string{workspaceobj.WorkspaceWriteWorktreesAnnotation: testForgedValue},
			},
		})

		fixture.reconcile(t)

		assert.True(t, apierrors.IsNotFound(fixture.client.Get(context.Background(), fixture.key, new(corev1.Pod))), "create no runtime Pod")
		assert.Equal(t, workspaceobj.ReasonReservedPodMetadataKey, fixture.readyReason(t))
	})
}

func (fixture podMetadataFixture) updateSpec(t *testing.T, mutate func(*workspacesv1alpha1.WorkspaceSpec)) {
	t.Helper()

	current := new(workspacesv1alpha1.Workspace)
	require.NoError(t, fixture.client.Get(context.Background(), fixture.key, current))
	mutate(&current.Spec)

	current.Generation++
	require.NoError(t, fixture.client.Update(context.Background(), current))
}

func (fixture podMetadataFixture) outdatedReason(t *testing.T) string {
	t.Helper()

	current := new(workspacesv1alpha1.Workspace)
	require.NoError(t, fixture.client.Get(context.Background(), fixture.key, current))
	outdated := meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionOutdated)
	require.NotNil(t, outdated)

	return outdated.Reason
}

func TestResolveWorkspaceCredentials(t *testing.T) {
	t.Parallel()

	const (
		toolMode         = "TOOL_MODE"
		codexAuthKey     = "auth.json"
		sshSecretName    = "bot-ssh-secret"
		sshKnownHostsKey = "known_hosts"
		httpBearerKey    = "bearer"
		sharedSecretName = "shared-secret"
		conflictToolPath = "/home/agent/.tool-conflict"
	)

	scheme := newTestScheme(t)

	newResolved := func(t *testing.T) *workspaceobj.ResolvedWorkspace {
		t.Helper()

		rt, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
		require.NoError(t, err)

		return &workspaceobj.ResolvedWorkspace{
			Runtime:     rt,
			Image:       "example.com/runner:latest",
			RCKubeImage: "example.com/rc-kube:latest",
		}
	}

	t.Run("projects ordered AgentCredential, Process Credential, and SSHPrivateKey Credential into Pod", func(t *testing.T) {
		t.Parallel()

		codexPrimarySecret := &corev1.Secret{
			Name: "codex-primary-secret", Namespace: testNamespace,
			Data: map[string][]byte{codexAuthKey: []byte(`{"token":"primary"}`)},
		}
		codexBackupSecret := &corev1.Secret{
			Name: "codex-backup-secret", Namespace: testNamespace,
			Data: map[string][]byte{codexAuthKey: []byte(`{"token":"backup"}`)},
		}
		processSecret := &corev1.Secret{
			Name: "tool-secret", Namespace: testNamespace,
			Data: map[string][]byte{"config.toml": []byte("key=value")},
		}
		sshSecret := &corev1.Secret{
			Name: sshSecretName, Namespace: testNamespace,
			Data: map[string][]byte{
				"id_ed25519":     []byte("PRIVATE-KEY"),
				sshKnownHostsKey: []byte("github.com ssh-ed25519 AAAA"),
			},
		}
		httpSecret := &corev1.Secret{
			Name: "http-secret", Namespace: testNamespace,
			Data: map[string][]byte{httpBearerKey: []byte("bearer-token")},
		}

		codexPrimary := &configsv1alpha1.AgentCredential{
			Name: "codex-primary", Namespace: testNamespace,
			Spec: configsv1alpha1.AgentCredentialSpec{
				Agent:        configsv1alpha1.AgentTypeCodex,
				SecretKeyRef: configsv1alpha1.SecretKeyReference{Name: "codex-primary-secret", Key: codexAuthKey},
			},
		}
		codexBackup := &configsv1alpha1.AgentCredential{
			Name: "codex-backup", Namespace: testNamespace,
			Spec: configsv1alpha1.AgentCredentialSpec{
				Agent:        configsv1alpha1.AgentTypeCodex,
				SecretKeyRef: configsv1alpha1.SecretKeyReference{Name: "codex-backup-secret", Key: codexAuthKey},
			},
		}
		processCred := &configsv1alpha1.Credential{
			Name: "tool-cred", Namespace: testNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Files: []configsv1alpha1.CredentialFile{
						{
							DataRef:   configsv1alpha1.SecretKeyReference{Name: "tool-secret", Key: "config.toml"},
							MountPath: "/home/agent/.config/tool/config.toml",
						},
					},
					Envs: []configsv1alpha1.CredentialEnv{
						{Name: toolMode, Value: "ci"},
					},
				},
			},
		}
		sshCred := &configsv1alpha1.Credential{
			Name: "bot-ssh", Namespace: testNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeSSHPrivateKey,
				SSHPrivateKey: &configsv1alpha1.SSHPrivateKeyCredential{
					PrivateKeyRef: configsv1alpha1.SecretKeyReference{Name: sshSecretName, Key: "id_ed25519"},
					KnownHostsRef: configsv1alpha1.SecretKeyReference{Name: sshSecretName, Key: sshKnownHostsKey},
				},
			},
		}
		httpCred := &configsv1alpha1.Credential{
			Name: "http-cred", Namespace: testNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeHTTPBearerToken,
				HTTPBearerToken: &configsv1alpha1.HTTPBearerTokenCredential{
					TokenRef: configsv1alpha1.SecretKeyReference{Name: "http-secret", Key: httpBearerKey},
				},
			},
		}

		ws := &workspacesv1alpha1.Workspace{
			Name: "ws-creds", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				AgentCredentialRefs: []workspacesv1alpha1.LocalReference{
					{Name: "codex-primary"},
					{Name: "codex-backup"},
				},
				CredentialRefs: []workspacesv1alpha1.LocalReference{
					{Name: "tool-cred"},
					{Name: "bot-ssh"},
					{Name: "http-cred"},
				},
			},
		}

		fakeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(
				codexPrimarySecret, codexBackupSecret, processSecret, sshSecret, httpSecret,
				codexPrimary, codexBackup, processCred, sshCred, httpCred, ws,
			).
			Build()
		r := &WorkspaceReconciler{Client: fakeClient, APIReader: fakeClient, Scheme: scheme}
		resolved := newResolved(t)

		credentials, err := workspaceobj.ResolveWorkspaceCredentials(
			t.Context(), r.kube().Client(),
			ws.Namespace,
			ws.Spec.AgentCredentialRefs,
			ws.Spec.CredentialRefs,
			resolved.Runtime,
		)
		require.NoError(t, err)
		resolved.ApplyCredentials(credentials)

		pod, err := workspaceobj.BuildRuntimePod(ws, resolved)
		require.NoError(t, err)

		mountsByPath := make(map[string]corev1.VolumeMount)
		for _, m := range pod.Spec.Containers[0].VolumeMounts {
			mountsByPath[m.MountPath] = m
		}

		volumesByName := make(map[string]corev1.Volume)
		for _, v := range pod.Spec.Volumes {
			volumesByName[v.Name] = v
		}

		// First codex AgentCredential wins and is mounted read-only with 0600 permissions.
		codexMount, ok := mountsByPath["/home/agent/.codex/auth.json"]
		require.True(t, ok, "codex auth.json mount must exist")
		assert.True(t, codexMount.ReadOnly)
		assert.Equal(t, codexAuthKey, codexMount.SubPath)

		codexVol := volumesByName[codexMount.Name]
		require.NotNil(t, codexVol.Secret)
		assert.Equal(t, "codex-primary-secret", codexVol.Secret.SecretName)
		require.NotNil(t, codexVol.Secret.DefaultMode)
		assert.Equal(t, int32(0o600), *codexVol.Secret.DefaultMode)

		// Process Credential file & env are projected.
		procMount, ok := mountsByPath["/home/agent/.config/tool/config.toml"]
		require.True(t, ok, "process credential file mount must exist")
		assert.True(t, procMount.ReadOnly)
		assert.Equal(t, "data", procMount.SubPath)
		assert.Contains(t, pod.Spec.Containers[0].Env, corev1.EnvVar{Name: toolMode, Value: "ci"})

		// SSHPrivateKey Credential key & known_hosts are projected under ~/.ssh.
		sshKeyMount, ok := mountsByPath["/home/agent/.ssh/bot-ssh"]
		require.True(t, ok, "ssh private key mount must exist")
		assert.True(t, sshKeyMount.ReadOnly)
		assert.Equal(t, "id_key", sshKeyMount.SubPath)

		sshKHMount, ok := mountsByPath["/home/agent/.ssh/bot-ssh.known_hosts"]
		require.True(t, ok, "ssh known_hosts mount must exist")
		assert.True(t, sshKHMount.ReadOnly)
		assert.Equal(t, sshKnownHostsKey, sshKHMount.SubPath)

		// Exactly 4 credential mounts (codex primary, process file, ssh key, ssh known_hosts).
		assert.Len(t, resolved.CredentialMounts, 4)

		// prepare-home-mounts creates nested parent directories as UID 1000 before SubPath mounts.
		prepare := findInitContainer(pod, rcplatform.PrepareHomeMountsContainerName)
		require.NotNil(t, prepare, "prepare-home-mounts init container must exist for nested home credentials")
		assert.Equal(t, []string{
			"mkdir",
			"-p",
			"--",
			"/home/agent/.codex",
			"/home/agent/.config/tool",
			"/home/agent/.ssh",
		}, prepare.Command)
		assert.Equal(t, []corev1.VolumeMount{
			{
				Name:      "home",
				MountPath: "/home/agent",
			},
		}, prepare.VolumeMounts)
	})

	t.Run("returns retryable rejection when AgentCredential is missing", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name: "ws-missing", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				AgentCredentialRefs: []workspacesv1alpha1.LocalReference{{Name: "missing-codex"}},
			},
		}

		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws).Build()
		r := &WorkspaceReconciler{Client: fakeClient, APIReader: fakeClient, Scheme: scheme}

		credentials, err := workspaceobj.ResolveWorkspaceCredentials(
			t.Context(), r.kube().Client(),
			ws.Namespace,
			ws.Spec.AgentCredentialRefs,
			ws.Spec.CredentialRefs,
			newResolved(t).Runtime,
		)
		require.Error(t, err)
		assert.Equal(t, workspaceobj.PodCredentials{}, credentials)
		assert.Contains(t, err.Error(), "missing-codex")
	})

	t.Run("returns no environment when a later credential is missing", func(t *testing.T) {
		t.Parallel()

		first := &configsv1alpha1.Credential{
			Name:      "first",
			Namespace: testNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Envs: []configsv1alpha1.CredentialEnv{
						{Name: toolMode, Value: "example"},
					},
				},
			},
		}
		ws := &workspacesv1alpha1.Workspace{
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				CredentialRefs: []workspacesv1alpha1.LocalReference{
					{Name: first.Name},
					{Name: "missing"},
				},
			},
		}
		r := &WorkspaceReconciler{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(first).Build()}

		credentials, err := workspaceobj.ResolveWorkspaceCredentials(
			t.Context(), r.kube().Client(),
			ws.Namespace,
			ws.Spec.AgentCredentialRefs,
			ws.Spec.CredentialRefs,
			newResolved(t).Runtime,
		)
		rejection, ok := asRejection(err)
		require.True(t, ok)
		assert.Equal(t, "CredentialNotFound", rejection.Reason)
		assert.Equal(t, workspaceobj.PodCredentials{}, credentials)
	})

	t.Run("discards earlier projections when Process Credential mount paths conflict", func(t *testing.T) {
		t.Parallel()

		secret := &corev1.Secret{
			Name: sharedSecretName, Namespace: testNamespace,
			Data: map[string][]byte{"a": []byte("1"), "b": []byte("2")},
		}
		credA := &configsv1alpha1.Credential{
			Name: "cred-a", Namespace: testNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Files: []configsv1alpha1.CredentialFile{
						{DataRef: configsv1alpha1.SecretKeyReference{Name: sharedSecretName, Key: "a"}, MountPath: conflictToolPath},
					},
				},
			},
		}
		credB := &configsv1alpha1.Credential{
			Name: "cred-b", Namespace: testNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Files: []configsv1alpha1.CredentialFile{
						{DataRef: configsv1alpha1.SecretKeyReference{Name: sharedSecretName, Key: "b"}, MountPath: conflictToolPath},
					},
				},
			},
		}
		ws := &workspacesv1alpha1.Workspace{
			Name: "ws-conflict", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				CredentialRefs: []workspacesv1alpha1.LocalReference{{Name: "cred-a"}, {Name: "cred-b"}},
			},
		}

		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(secret, credA, credB, ws).Build()
		r := &WorkspaceReconciler{Client: fakeClient, APIReader: fakeClient, Scheme: scheme}

		credentials, err := workspaceobj.ResolveWorkspaceCredentials(
			t.Context(), r.kube().Client(),
			ws.Namespace,
			ws.Spec.AgentCredentialRefs,
			ws.Spec.CredentialRefs,
			newResolved(t).Runtime,
		)
		require.Error(t, err)
		assert.Equal(t, workspaceobj.PodCredentials{}, credentials)
		assert.Contains(t, err.Error(), conflictToolPath)
	})
}

func TestReconcileDataPlane(t *testing.T) {
	t.Parallel()

	t.Run("keeps the SPIFFE volume and token idempotent", func(t *testing.T) {
		t.Parallel()

		const (
			wsNamespace = "team-a"
			gwID        = "spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway"
		)

		scheme := newTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name:      "dev-abc",
			Namespace: wsNamespace,
			UID:       "ws-uid-spiffe",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DataPlane: &workspacesv1alpha1.WorkspaceDataPlaneSpec{
					Enabled: true,
					SSH:     &workspacesv1alpha1.WorkspaceDataPlaneSSHSpec{Enabled: true},
				},
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(ws).
			Build()

		reconciler := &WorkspaceReconciler{
			Client: kubeClient,
			Scheme: scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.DataPlane.GatewaySPIFFEID = gwID
			}),
		}

		ctx := context.Background()
		resolved := &workspaceobj.ResolvedWorkspace{
			ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
		}
		domainWS := &workspace.Workspace{
			Raw:  ws,
			Plan: resolved,
		}
		err := domainWS.SyncDataPlane(ctx, reconciler.kube().Client(), reconciler.kube().LiveReader())
		require.NoError(t, err)
		require.NotNil(t, resolved.DataPlane)
		require.NotNil(t, resolved.DataPlaneStatus)
		require.Equal(t, gwID, resolved.DataPlane.GatewaySPIFFEID)
		require.Equal(t, "/spiffe-workload-api", resolved.DataPlane.SPIFFESocketDir)
		require.Equal(t, "spire-agent.sock", resolved.DataPlane.SPIFFESocketFile)
		require.True(t, resolved.DataPlane.EnableSSH)
		require.Empty(t, resolved.DataPlaneStatus.ServerCertSecretName)
		require.Equal(t, "dev-abc-data-plane-token", resolved.DataPlaneStatus.AccessTokenSecretName)

		tokenSecret := &corev1.Secret{}
		require.NoError(t, kubeClient.Get(ctx, types.NamespacedName{Namespace: wsNamespace, Name: "dev-abc-data-plane-token"}, tokenSecret))
		firstToken := string(tokenSecret.Data[gateway.DefaultAccessTokenSecretKey])
		require.GreaterOrEqual(t, len(firstToken), dataplanesecrets.MinTokenSize)

		// Re-running SyncDataPlane must be idempotent and keep the same token.
		err = domainWS.SyncDataPlane(ctx, reconciler.kube().Client(), reconciler.kube().LiveReader())
		require.NoError(t, err)

		tokenSecret2 := &corev1.Secret{}
		require.NoError(t, kubeClient.Get(ctx, types.NamespacedName{Namespace: wsNamespace, Name: "dev-abc-data-plane-token"}, tokenSecret2))
		require.Equal(t, firstToken, string(tokenSecret2.Data[gateway.DefaultAccessTokenSecretKey]))

		// Must NOT create any CA or TLS Secret.
		caSecret := &corev1.Secret{}
		require.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, types.NamespacedName{Namespace: wsNamespace, Name: "rc-data-plane-ca"}, caSecret)))

		tlsSecret := &corev1.Secret{}
		require.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, types.NamespacedName{Namespace: wsNamespace, Name: "dev-abc-data-plane-tls"}, tlsSecret)))
	})

	t.Run("requires the gateway SPIFFE ID", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name:      "demo",
			Namespace: "dataplane-missing-id",
			UID:       "ws-uid-2",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DataPlane: &workspacesv1alpha1.WorkspaceDataPlaneSpec{
					Enabled: true,
				},
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(ws).
			Build()

		reconciler := &WorkspaceReconciler{
			Client: kubeClient,
			Scheme: scheme,
			Config: newTestManagerConfigStore(t),
		}

		resolved := &workspaceobj.ResolvedWorkspace{
			ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, context.Background(), ws),
		}
		err := (&workspace.Workspace{
			Raw:  ws,
			Plan: resolved,
		}).SyncDataPlane(context.Background(), reconciler.kube().Client(), reconciler.kube().LiveReader())
		require.ErrorContains(t, err, "data plane gateway SPIFFE ID is not configured")
	})

	t.Run("uses the Pod certificate signer", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name:      "demo-pcr",
			Namespace: testTenantA,
			UID:       "ws-uid-pcr",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DataPlane: &workspacesv1alpha1.WorkspaceDataPlaneSpec{
					Enabled: true,
				},
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(ws).
			Build()

		reconciler := &WorkspaceReconciler{
			Client: kubeClient,
			Scheme: scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.DataPlane.GatewaySPIFFEID = "spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway"
				cfg.DataPlane.PodCertificateSigner = " spiffe.io/spire "
			}),
		}

		resolved := &workspaceobj.ResolvedWorkspace{
			ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, t.Context(), ws),
		}
		err := (&workspace.Workspace{
			Raw:  ws,
			Plan: resolved,
		}).SyncDataPlane(t.Context(), reconciler.kube().Client(), reconciler.kube().LiveReader())
		require.NoError(t, err)
		require.NotNil(t, resolved.DataPlane)
		require.Equal(t, "spiffe.io/spire", resolved.DataPlane.PodCertificateSigner)
	})
}

func TestDataPlaneAccessTokenReference(t *testing.T) {
	t.Parallel()

	ws := new(workspacesv1alpha1.Workspace)
	ws.Namespace = "sample"
	ref := new(corev1.SecretKeySelector)
	ref.Name = "access"
	ref.Key = gateway.DefaultAccessTokenSecretKey
	ws.Spec.DataPlane = &workspacesv1alpha1.WorkspaceDataPlaneSpec{
		Enabled:              true,
		AccessTokenSecretRef: ref,
	}
	r := &WorkspaceReconciler{
		Client: fake.NewClientBuilder().Build(),
		Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
			cfg.DataPlane.GatewaySPIFFEID = "spiffe://example.org/gateway"
		}),
	}
	ctx := t.Context()
	resolved := &workspaceobj.ResolvedWorkspace{
		ManagerConfig: resolveTestWorkspaceConfig(t, r, ctx, ws),
	}
	domainWS := &workspace.Workspace{
		Raw:  ws,
		Plan: resolved,
	}

	err := domainWS.SyncDataPlane(ctx, r.kube().Client(), r.kube().LiveReader())

	require.Nil(t, resolved.DataPlane)
	require.Nil(t, resolved.DataPlaneStatus)

	rej, ok := asRejection(err)
	require.True(t, ok)
	require.Zero(t, rej.RetryAfter, "the Secret watch wakes the Workspace")
	require.Equal(t, workspacesv1alpha1.WorkspaceReasonAccessTokenNotFound, rej.Reason)

	secret := &corev1.Secret{
		Name:      ref.Name,
		Namespace: ws.Namespace,
		Data:      map[string][]byte{ref.Key: make([]byte, dataplanesecrets.MinTokenSize)},
	}
	require.NoError(t, r.Create(ctx, secret))
	err = domainWS.SyncDataPlane(ctx, r.kube().Client(), r.kube().LiveReader())
	require.NoError(t, err)
	require.NotNil(t, resolved.DataPlaneStatus)
	require.Equal(t, ref.Name, resolved.DataPlaneStatus.AccessTokenSecretName)
}

func TestCompileWorkspaceServices(t *testing.T) {
	t.Parallel()

	t.Run("inherits the Workspace environment", func(t *testing.T) {
		t.Parallel()

		ws := serviceWorkspace()

		services, environment, reason, _ := workspaceobj.CompileWorkspaceServices(ws)

		require.Empty(t, reason)
		require.Len(t, services, 1)
		assert.Equal(t, processruntime.Service{
			Name:             testServiceName,
			Command:          []string{testServiceCommand, testServiceArgument},
			WorkingDirectory: "/workspace/app",
			Environment:      map[string]string{testModeVariable: "service"},
			EnvironmentFrom: map[string]string{
				"GATEWAY":           processruntime.ServiceEnvironmentPrefix + "0",
				testServiceVariable: processruntime.ServiceEnvironmentPrefix + "1",
			},
		}, services[0], "the service env overrides the Workspace env, as a WorkspaceExec env does")
		require.Len(t, environment, 2)
		assert.Equal(t, processruntime.ServiceEnvironmentPrefix+"1", environment[1].Name)
		assert.Equal(t, testServiceSecret, environment[1].ValueFrom.SecretKeyRef.Name, "Kubernetes reads the Secret; rc never copies its value")

		again, _, _, _ := workspaceobj.CompileWorkspaceServices(ws)
		assert.Equal(t, services, again, "the compiled form is deterministic because it is hashed")
	})

	t.Run("rejects field references", func(t *testing.T) {
		t.Parallel()

		ws := serviceWorkspace()
		ws.Spec.Env = append(ws.Spec.Env, corev1.EnvVar{
			Name:      "NODE",
			ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "spec.nodeName"}},
		})

		_, _, reason, message := workspaceobj.CompileWorkspaceServices(ws)

		assert.Equal(t, workspaceobj.ReasonInvalidServiceEnvironment, reason, "a WorkspaceExec cannot read field references either")
		assert.Contains(t, message, "NODE")
	})
}

func TestResolveWorkspaceServices(t *testing.T) {
	t.Parallel()

	t.Run("reports missing references", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newTestScheme(t)

		configMap := &corev1.ConfigMap{Name: testGatewayConfigMap, Namespace: testNamespace}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(configMap).Build()
		reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Config: newTestManagerConfigStore(t)}
		ws := serviceWorkspace()
		resolved := &workspaceobj.ResolvedWorkspace{
			ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
		}

		domainWS := &workspace.Workspace{Raw: ws, Plan: resolved}

		err := domainWS.ResolveServices(ctx, reconciler.kube().Client())
		rej, ok := conditions.AsBlockedError(err)
		require.True(t, ok, "got %v", err)
		assert.Equal(t, "SecretNotFound", rej.Reason, "report a missing Secret on the Workspace instead of a stuck container")
		assert.Zero(t, rej.RetryAfter, "the Secret watch wakes the Workspace instead of a poll")
		assert.Contains(t, rej.Message, testServiceSecret)

		secret := &corev1.Secret{Name: testServiceSecret, Namespace: testNamespace}
		require.NoError(t, kubeClient.Create(ctx, secret))
		require.NoError(t, domainWS.ResolveServices(ctx, reconciler.kube().Client()))
		assert.Len(t, resolved.Services, 1)
		assert.Len(t, resolved.ServiceEnvironment, 2)
	})
}

func TestWorkspaceTopologyTracksServices(t *testing.T) {
	t.Parallel()

	platform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
	require.NoError(t, err)

	ws := serviceWorkspace()
	ws.Spec.Services = nil
	plain := &workspaceobj.ResolvedWorkspace{Runtime: platform, Image: testLinuxImage}
	withoutServices, err := workspaceobj.ComputePlanFingerprint(ws, plain)
	require.NoError(t, err)

	ws.Spec.Env = append(ws.Spec.Env, corev1.EnvVar{Name: "EXTRA", Value: "1"})
	changedEnv, err := workspaceobj.ComputePlanFingerprint(ws, plain)
	require.NoError(t, err)
	assert.Equal(t, withoutServices, changedEnv, "without services, env is read per execution and needs no new runtime")

	ws = serviceWorkspace()
	services, environment, _, _ := workspaceobj.CompileWorkspaceServices(ws)
	withServices := &workspaceobj.ResolvedWorkspace{Runtime: platform, Image: testLinuxImage, Services: services, ServiceEnvironment: environment}
	first, err := workspaceobj.ComputePlanFingerprint(ws, withServices)
	require.NoError(t, err)
	assert.NotEqual(t, withoutServices, first, "adding a service takes a new runtime")

	ws.Spec.Env = append(ws.Spec.Env, corev1.EnvVar{Name: "EXTRA", Value: "1"})
	services, environment, _, _ = workspaceobj.CompileWorkspaceServices(ws)
	withServices = &workspaceobj.ResolvedWorkspace{
		Runtime:            platform,
		Image:              testLinuxImage,
		Services:           services,
		ServiceEnvironment: environment,
		RCKubeImage:        testRCKubeImage,
	}
	second, err := workspaceobj.ComputePlanFingerprint(ws, withServices)
	require.NoError(t, err)
	assert.NotEqual(t, first, second, "a service sees the Workspace env, so a change takes a new runtime")

	pod, err := workspaceobj.BuildRuntimePod(ws, withServices)
	require.NoError(t, err)
	assert.Equal(t, second, pod.Annotations[workspaceobj.WorkspacePlanFingerprintAnnotation])
	assert.Contains(t, pod.Spec.Containers[0].Args, "--services")
	assert.Equal(t, environment, pod.Spec.Containers[0].Env)
}
