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
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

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
			newTestSession(t.Context(), r),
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
			newTestSession(t.Context(), r),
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
			newTestSession(t.Context(), r),
			ws.Namespace,
			ws.Spec.AgentCredentialRefs,
			ws.Spec.CredentialRefs,
			newResolved(t).Runtime,
		)
		rejection, ok := stderrors.AsType[*reconcilex.ConditionError](err)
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
			newTestSession(t.Context(), r),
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
