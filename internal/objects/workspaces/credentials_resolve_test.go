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

package workspaces

import (
	stderrors "errors"
	"testing"

	"github.com/nekomeowww/rc/pkg/k8s/conditions"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
)

func newCredentialTestClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()

	return k8stest.NewFakeClient(t, objs...)
}

func TestValidateSecretKey(t *testing.T) {
	t.Parallel()

	const (
		ns             = "cred-ns"
		authSecretName = "auth-secret"
		tokenKey       = "token"
	)

	t.Run("accepts existing secret with requested key", func(t *testing.T) {
		t.Parallel()

		secret := &corev1.Secret{
			Name:      authSecretName,
			Namespace: ns,
			Data: map[string][]byte{
				tokenKey: []byte("value"),
			},
		}

		err := ValidateSecretKey(
			t.Context(), newCredentialTestClient(t, secret),
			ns,
			configsv1alpha1.SecretKeyReference{Name: authSecretName, Key: tokenKey},
			"Credential auth",
		)
		require.NoError(t, err)
	})

	t.Run("returns retryable SecretNotFound when secret is absent", func(t *testing.T) {
		t.Parallel()

		err := ValidateSecretKey(
			t.Context(), newCredentialTestClient(t),
			ns,
			configsv1alpha1.SecretKeyReference{Name: "missing", Key: tokenKey},
			"Credential auth",
		)
		condErr, ok := stderrors.AsType[*conditions.BlockedError](err)
		require.True(t, ok)
		assert.Equal(t, ReasonSecretNotFound, condErr.Reason)
		assert.Equal(t, "Referenced Credential auth Secret missing does not exist", condErr.Message)
	})

	t.Run("returns retryable SecretKeyNotFound when key is absent", func(t *testing.T) {
		t.Parallel()

		secret := &corev1.Secret{
			Name:      authSecretName,
			Namespace: ns,
			Data: map[string][]byte{
				"other": []byte("value"),
			},
		}

		err := ValidateSecretKey(
			t.Context(), newCredentialTestClient(t, secret),
			ns,
			configsv1alpha1.SecretKeyReference{Name: authSecretName, Key: tokenKey},
			"Credential auth",
		)
		condErr, ok := stderrors.AsType[*conditions.BlockedError](err)
		require.True(t, ok)
		assert.Equal(t, ReasonSecretKeyNotFound, condErr.Reason)
		assert.Equal(t, "Referenced Credential auth Secret auth-secret has no key token", condErr.Message)
	})
}

func TestResolveWorkspaceCredentials(t *testing.T) {
	t.Parallel()

	const (
		ns               = "cred-ns"
		codexAuthKey     = "auth.json"
		codexPrimaryName = "codex-primary"
		procSecretName   = "proc-sec"
		procConfigKey    = "cfg"
		procCredName     = "proc-cred"
		sshSecretName    = "ssh-sec"
		sshPrivateKeyKey = "id_ed25519"
		knownHostsKey    = "known_hosts"
		sshCredName      = "ssh-cred"
		sharedSecretName = "shared-sec"
		toolEnv          = "TOOL_MODE"
		toolValueOne     = "mode-one"
		envCredPrimary   = "cred-env-primary"
	)

	linuxRuntime, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
	require.NoError(t, err)

	t.Run("projects ordered AgentCredential, Process, and SSHPrivateKey credentials and skips HTTP credentials", func(t *testing.T) {
		t.Parallel()

		objs := []client.Object{
			&corev1.Secret{
				Name:      "codex-1-sec",
				Namespace: ns,
				Data:      map[string][]byte{codexAuthKey: []byte(`{"token":"1"}`)},
			},
			&corev1.Secret{
				Name:      "codex-2-sec",
				Namespace: ns,
				Data:      map[string][]byte{codexAuthKey: []byte(`{"token":"2"}`)},
			},
			&corev1.Secret{
				Name:      procSecretName,
				Namespace: ns,
				Data:      map[string][]byte{procConfigKey: []byte("k=v")},
			},
			&corev1.Secret{
				Name:      sshSecretName,
				Namespace: ns,
				Data: map[string][]byte{
					sshPrivateKeyKey: []byte("KEY"),
					knownHostsKey:    []byte("HOST"),
				},
			},
			&configsv1alpha1.AgentCredential{
				Name:      codexPrimaryName,
				Namespace: ns,
				Spec: configsv1alpha1.AgentCredentialSpec{
					Agent:        configsv1alpha1.AgentTypeCodex,
					SecretKeyRef: configsv1alpha1.SecretKeyReference{Name: "codex-1-sec", Key: codexAuthKey},
				},
			},
			&configsv1alpha1.AgentCredential{
				Name:      "codex-backup",
				Namespace: ns,
				Spec: configsv1alpha1.AgentCredentialSpec{
					Agent:        configsv1alpha1.AgentTypeCodex,
					SecretKeyRef: configsv1alpha1.SecretKeyReference{Name: "codex-2-sec", Key: codexAuthKey},
				},
			},
			&configsv1alpha1.Credential{
				Name:      procCredName,
				Namespace: ns,
				Spec: configsv1alpha1.CredentialSpec{
					Type: configsv1alpha1.CredentialTypeProcess,
					Process: &configsv1alpha1.ProcessCredential{
						Files: []configsv1alpha1.CredentialFile{
							{
								DataRef:   configsv1alpha1.SecretKeyReference{Name: procSecretName, Key: procConfigKey},
								MountPath: "/home/agent/.config/tool/cfg",
							},
						},
						Envs: []configsv1alpha1.CredentialEnv{
							{Name: toolEnv, Value: "ci"},
						},
					},
				},
			},
			&configsv1alpha1.Credential{
				Name:      sshCredName,
				Namespace: ns,
				Spec: configsv1alpha1.CredentialSpec{
					Type: configsv1alpha1.CredentialTypeSSHPrivateKey,
					SSHPrivateKey: &configsv1alpha1.SSHPrivateKeyCredential{
						PrivateKeyRef: configsv1alpha1.SecretKeyReference{Name: sshSecretName, Key: sshPrivateKeyKey},
						KnownHostsRef: configsv1alpha1.SecretKeyReference{Name: sshSecretName, Key: knownHostsKey},
					},
				},
			},
			&configsv1alpha1.Credential{
				Name:      "http-cred",
				Namespace: ns,
				Spec: configsv1alpha1.CredentialSpec{
					Type: configsv1alpha1.CredentialTypeHTTPBearerToken,
					HTTPBearerToken: &configsv1alpha1.HTTPBearerTokenCredential{
						TokenRef: configsv1alpha1.SecretKeyReference{Name: "unused", Key: "bearer"},
					},
				},
			},
		}

		creds, resolveErr := ResolveWorkspaceCredentials(
			t.Context(), newCredentialTestClient(t, objs...),
			ns,
			[]workspacesv1alpha1.LocalReference{
				{Name: codexPrimaryName},
				{Name: "codex-backup"},
			},
			[]workspacesv1alpha1.LocalReference{
				{Name: procCredName},
				{Name: sshCredName},
				{Name: "http-cred"},
			},
			linuxRuntime,
		)
		require.NoError(t, resolveErr)
		assert.Len(t, creds.Volumes, 4)
		assert.Len(t, creds.Mounts, 4)
		assert.Equal(t, "codex-1-sec", creds.Volumes[0].Secret.SecretName)
		assert.Equal(t, "/home/agent/.codex/auth.json", creds.Mounts[0].MountPath)
		assert.Equal(t, "/home/agent/.config/tool/cfg", creds.Mounts[1].MountPath)
		assert.Equal(t, "/home/agent/.ssh/ssh-cred", creds.Mounts[2].MountPath)
		assert.Equal(t, "/home/agent/.ssh/ssh-cred.known_hosts", creds.Mounts[3].MountPath)
		assert.Equal(t, []corev1.EnvVar{{Name: toolEnv, Value: "ci"}}, creds.Environment)
	})

	t.Run("rejects missing AgentCredential and missing Credential with retryable errors", func(t *testing.T) {
		t.Parallel()

		_, agentErr := ResolveWorkspaceCredentials(
			t.Context(), newCredentialTestClient(t),
			ns,
			[]workspacesv1alpha1.LocalReference{{Name: "missing-agent"}},
			nil,
			linuxRuntime,
		)
		agentCond, ok := stderrors.AsType[*conditions.BlockedError](agentErr)
		require.True(t, ok)
		assert.Equal(t, ReasonAgentCredentialNotFound, agentCond.Reason)

		_, credErr := ResolveWorkspaceCredentials(
			t.Context(), newCredentialTestClient(t),
			ns,
			nil,
			[]workspacesv1alpha1.LocalReference{{Name: "missing-cred"}},
			linuxRuntime,
		)
		credCond, ok := stderrors.AsType[*conditions.BlockedError](credErr)
		require.True(t, ok)
		assert.Equal(t, ReasonCredentialNotFound, credCond.Reason)
	})

	t.Run("rejects malformed Process and SSHPrivateKey credentials permanently", func(t *testing.T) {
		t.Parallel()

		badProcess := &configsv1alpha1.Credential{
			Name:      "bad-proc",
			Namespace: ns,
			Spec:      configsv1alpha1.CredentialSpec{Type: configsv1alpha1.CredentialTypeProcess},
		}
		badSSH := &configsv1alpha1.Credential{
			Name:      "bad-ssh",
			Namespace: ns,
			Spec:      configsv1alpha1.CredentialSpec{Type: configsv1alpha1.CredentialTypeSSHPrivateKey},
		}

		_, procErr := ResolveWorkspaceCredentials(
			t.Context(), newCredentialTestClient(t, badProcess),
			ns,
			nil,
			[]workspacesv1alpha1.LocalReference{{Name: "bad-proc"}},
			linuxRuntime,
		)
		procCond, ok := stderrors.AsType[*conditions.BlockedError](procErr)
		require.True(t, ok)
		assert.Equal(t, ReasonInvalidCredential, procCond.Reason)

		_, sshErr := ResolveWorkspaceCredentials(
			t.Context(), newCredentialTestClient(t, badSSH),
			ns,
			nil,
			[]workspacesv1alpha1.LocalReference{{Name: "bad-ssh"}},
			linuxRuntime,
		)
		sshCond, ok := stderrors.AsType[*conditions.BlockedError](sshErr)
		require.True(t, ok)
		assert.Equal(t, ReasonInvalidCredential, sshCond.Reason)
	})

	t.Run("rejects conflicting file paths and conflicting env values permanently", func(t *testing.T) {
		t.Parallel()

		sharedSecret := &corev1.Secret{
			Name:      sharedSecretName,
			Namespace: ns,
			Data: map[string][]byte{
				"a": []byte("1"),
				"b": []byte("2"),
			},
		}
		pathA := &configsv1alpha1.Credential{
			Name:      "path-a",
			Namespace: ns,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Files: []configsv1alpha1.CredentialFile{
						{DataRef: configsv1alpha1.SecretKeyReference{Name: sharedSecretName, Key: "a"}, MountPath: "/home/agent/.dup"},
					},
				},
			},
		}
		pathB := &configsv1alpha1.Credential{
			Name:      "path-b",
			Namespace: ns,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Files: []configsv1alpha1.CredentialFile{
						{DataRef: configsv1alpha1.SecretKeyReference{Name: sharedSecretName, Key: "b"}, MountPath: "/home/agent/.dup"},
					},
				},
			},
		}

		_, pathErr := ResolveWorkspaceCredentials(
			t.Context(), newCredentialTestClient(t, sharedSecret, pathA, pathB),
			ns,
			nil,
			[]workspacesv1alpha1.LocalReference{
				{Name: "path-a"},
				{Name: "path-b"},
			},
			linuxRuntime,
		)
		pathCond, ok := stderrors.AsType[*conditions.BlockedError](pathErr)
		require.True(t, ok)
		assert.Equal(t, ReasonCredentialConflict, pathCond.Reason)

		envA := &configsv1alpha1.Credential{
			Name:      envCredPrimary,
			Namespace: ns,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Envs: []configsv1alpha1.CredentialEnv{
						{Name: toolEnv, Value: toolValueOne},
					},
				},
			},
		}
		envB := &configsv1alpha1.Credential{
			Name:      "cred-env-conflict",
			Namespace: ns,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Envs: []configsv1alpha1.CredentialEnv{
						{Name: toolEnv, Value: "mode-two"},
					},
				},
			},
		}
		envDupSame := &configsv1alpha1.Credential{
			Name:      "cred-env-same",
			Namespace: ns,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Envs: []configsv1alpha1.CredentialEnv{
						{Name: toolEnv, Value: toolValueOne},
					},
				},
			},
		}

		// Matching duplicate env values are deduplicated rather than rejected.
		deduped, dedupErr := ResolveWorkspaceCredentials(
			t.Context(), newCredentialTestClient(t, envA, envDupSame),
			ns,
			nil,
			[]workspacesv1alpha1.LocalReference{
				{Name: envCredPrimary},
				{Name: "cred-env-same"},
			},
			linuxRuntime,
		)
		require.NoError(t, dedupErr)
		assert.Equal(t, []corev1.EnvVar{{Name: toolEnv, Value: toolValueOne}}, deduped.Environment)

		_, envErr := ResolveWorkspaceCredentials(
			t.Context(), newCredentialTestClient(t, envA, envB),
			ns,
			nil,
			[]workspacesv1alpha1.LocalReference{
				{Name: envCredPrimary},
				{Name: "cred-env-conflict"},
			},
			linuxRuntime,
		)
		envCond, ok := stderrors.AsType[*conditions.BlockedError](envErr)
		require.True(t, ok)
		assert.Equal(t, ReasonCredentialConflict, envCond.Reason)
	})

	t.Run("omits Secret volumes and mounts for runtimes without projection support while preserving validation and literal env", func(t *testing.T) {
		t.Parallel()

		hypervRuntime, rtErr := podspec.Resolve(podspec.Target{
			OS: corev1.Windows,
			Placement: podspec.Placement{
				NodeSelector: map[string]string{
					podspec.VirtualKubeletProviderKey: podspec.HyperVVirtualKubeletProvider,
				},
			},
		})
		require.NoError(t, rtErr)

		darwinRuntime, rtErr := podspec.Resolve(podspec.Target{OS: podspec.Darwin})
		require.NoError(t, rtErr)

		newObjs := func() []client.Object {
			return []client.Object{
				&corev1.Secret{
					Name:      "codex-sec",
					Namespace: ns,
					Data:      map[string][]byte{codexAuthKey: []byte(`{"token":"1"}`)},
				},
				&corev1.Secret{
					Name:      procSecretName,
					Namespace: ns,
					Data:      map[string][]byte{procConfigKey: []byte("k=v")},
				},
				&corev1.Secret{
					Name:      sshSecretName,
					Namespace: ns,
					Data: map[string][]byte{
						sshPrivateKeyKey: []byte("KEY"),
						knownHostsKey:    []byte("HOST"),
					},
				},
				&configsv1alpha1.AgentCredential{
					Name:      codexPrimaryName,
					Namespace: ns,
					Spec: configsv1alpha1.AgentCredentialSpec{
						Agent:        configsv1alpha1.AgentTypeCodex,
						SecretKeyRef: configsv1alpha1.SecretKeyReference{Name: "codex-sec", Key: codexAuthKey},
					},
				},
				&configsv1alpha1.Credential{
					Name:      procCredName,
					Namespace: ns,
					Spec: configsv1alpha1.CredentialSpec{
						Type: configsv1alpha1.CredentialTypeProcess,
						Process: &configsv1alpha1.ProcessCredential{
							Files: []configsv1alpha1.CredentialFile{
								{
									DataRef:   configsv1alpha1.SecretKeyReference{Name: procSecretName, Key: procConfigKey},
									MountPath: "/home/agent/.config/tool/cfg",
								},
							},
							Envs: []configsv1alpha1.CredentialEnv{
								{Name: toolEnv, Value: "ci"},
							},
						},
					},
				},
				&configsv1alpha1.Credential{
					Name:      sshCredName,
					Namespace: ns,
					Spec: configsv1alpha1.CredentialSpec{
						Type: configsv1alpha1.CredentialTypeSSHPrivateKey,
						SSHPrivateKey: &configsv1alpha1.SSHPrivateKeyCredential{
							PrivateKeyRef: configsv1alpha1.SecretKeyReference{Name: sshSecretName, Key: sshPrivateKeyKey},
							KnownHostsRef: configsv1alpha1.SecretKeyReference{Name: sshSecretName, Key: knownHostsKey},
						},
					},
				},
			}
		}

		for _, testCase := range []struct {
			name    string
			runtime podspec.Runtime
		}{
			{name: "hyperv", runtime: hypervRuntime},
			{name: "darwin", runtime: darwinRuntime},
		} {
			t.Run(testCase.name, func(t *testing.T) {
				t.Parallel()

				creds, resolveErr := ResolveWorkspaceCredentials(
					t.Context(), newCredentialTestClient(t, newObjs()...),
					ns,
					[]workspacesv1alpha1.LocalReference{{Name: codexPrimaryName}},
					[]workspacesv1alpha1.LocalReference{
						{Name: procCredName},
						{Name: sshCredName},
					},
					testCase.runtime,
				)
				require.NoError(t, resolveErr)
				assert.Empty(t, creds.Volumes)
				assert.Empty(t, creds.Mounts)
				assert.Equal(t, []corev1.EnvVar{{Name: toolEnv, Value: "ci"}}, creds.Environment)
			})
		}
	})
}
