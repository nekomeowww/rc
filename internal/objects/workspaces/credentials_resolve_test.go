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
		sshSecretName    = "ssh-sec"
		knownHostsKey    = "known_hosts"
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
				Name:      "proc-sec",
				Namespace: ns,
				Data:      map[string][]byte{"cfg": []byte("k=v")},
			},
			&corev1.Secret{
				Name:      sshSecretName,
				Namespace: ns,
				Data: map[string][]byte{
					"id_ed25519":  []byte("KEY"),
					knownHostsKey: []byte("HOST"),
				},
			},
			&configsv1alpha1.AgentCredential{
				Name:      "codex-primary",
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
				Name:      "proc-cred",
				Namespace: ns,
				Spec: configsv1alpha1.CredentialSpec{
					Type: configsv1alpha1.CredentialTypeProcess,
					Process: &configsv1alpha1.ProcessCredential{
						Files: []configsv1alpha1.CredentialFile{
							{
								DataRef:   configsv1alpha1.SecretKeyReference{Name: "proc-sec", Key: "cfg"},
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
				Name:      "ssh-cred",
				Namespace: ns,
				Spec: configsv1alpha1.CredentialSpec{
					Type: configsv1alpha1.CredentialTypeSSHPrivateKey,
					SSHPrivateKey: &configsv1alpha1.SSHPrivateKeyCredential{
						PrivateKeyRef: configsv1alpha1.SecretKeyReference{Name: sshSecretName, Key: "id_ed25519"},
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

		agents := []workspacesv1alpha1.LocalReference{
			{Name: "codex-primary"},
			{Name: "codex-backup"},
		}
		refs := []workspacesv1alpha1.LocalReference{
			{Name: "proc-cred"},
			{Name: "ssh-cred"},
			{Name: "http-cred"},
		}

		// ROOT CAUSE: Non-Linux credentials fell back to direct Secret mounts
		// even on VMs that only support validation and literal environment values.
		// Reference: https://github.com/nekomeowww/rc/pull/634
		for _, tc := range []struct {
			name   string
			target podspec.Target
		}{
			{
				name: "Hyper-V VM",
				target: podspec.Target{
					OS: corev1.Windows,
					Placement: podspec.Placement{
						NodeSelector: map[string]string{podspec.VirtualKubeletProviderKey: podspec.HyperVVirtualKubeletProvider},
					},
				},
			},
			{name: "Darwin", target: podspec.Target{OS: podspec.Darwin}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				platform, err := podspec.Resolve(tc.target)
				require.NoError(t, err)

				kube := newCredentialTestClient(t, objs...)
				got, err := ResolveWorkspaceCredentials(t.Context(), kube, ns, agents, refs, platform)
				require.NoError(t, err)
				assert.Equal(t, PodCredentials{Environment: []corev1.EnvVar{{Name: toolEnv, Value: "ci"}}}, got)

				duplicate := []workspacesv1alpha1.LocalReference{refs[0], refs[0]}
				_, err = ResolveWorkspaceCredentials(t.Context(), kube, ns, nil, duplicate, platform)
				blocked, ok := stderrors.AsType[*conditions.BlockedError](err)
				require.True(t, ok)
				assert.Equal(t, ReasonCredentialConflict, blocked.Reason)

				secret := &corev1.Secret{Name: sshSecretName, Namespace: ns}
				require.NoError(t, kube.Delete(t.Context(), secret))
				_, err = ResolveWorkspaceCredentials(t.Context(), kube, ns, agents, refs, platform)
				blocked, ok = stderrors.AsType[*conditions.BlockedError](err)
				require.True(t, ok)
				assert.Equal(t, ReasonSecretNotFound, blocked.Reason)

				require.NoError(t, kube.Create(t.Context(), secret))
				_, err = ResolveWorkspaceCredentials(t.Context(), kube, ns, agents, refs, platform)
				blocked, ok = stderrors.AsType[*conditions.BlockedError](err)
				require.True(t, ok)
				assert.Equal(t, ReasonSecretKeyNotFound, blocked.Reason)
			})
		}

		creds, resolveErr := ResolveWorkspaceCredentials(t.Context(), newCredentialTestClient(t, objs...), ns, agents, refs, linuxRuntime)
		require.NoError(t, resolveErr)
		assert.Empty(t, creds.Volumes, "Linux home credentials are consolidated into the staged Projected volume")
		assert.Empty(t, creds.Mounts, "Linux home credentials are symlinked from tmpfs instead of SubPath-mounted")
		require.NotNil(t, creds.SourcesVolume)
		require.NotNil(t, creds.SourcesVolume.Projected)
		require.NotNil(t, creds.SourcesVolume.Projected.DefaultMode)
		assert.Equal(t, int32(0o440), *creds.SourcesVolume.Projected.DefaultMode)
		require.Len(t, creds.StagedSources, 4)
		assert.Equal(t, "codex-1-sec", creds.StagedSources[0].SecretName)
		require.NotNil(t, creds.Staging)
		require.Len(t, creds.Staging.Files, 4)
		assert.Equal(t, "/home/agent/.codex/auth.json", creds.Staging.Files[0].Target)
		assert.Equal(t, "/home/agent/.config/tool/cfg", creds.Staging.Files[1].Target)
		assert.Equal(t, "/home/agent/.ssh/ssh-cred", creds.Staging.Files[2].Target)
		assert.Equal(t, "/home/agent/.ssh/ssh-cred.known_hosts", creds.Staging.Files[3].Target)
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
}

func TestResolveWorkspaceCredentialsCanonicalizesLinuxPathsAndDetectsSSHConfigConflicts(t *testing.T) {
	t.Parallel()

	const ns = "cred-ns"

	linuxRuntime, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
	require.NoError(t, err)

	t.Run("canonicalizes non-canonical Linux ProcessCredential paths for staged and direct mounts", func(t *testing.T) {
		t.Parallel()

		const appSecretName = "app-secret"

		secret := &corev1.Secret{
			Name:      appSecretName,
			Namespace: ns,
			Data: map[string][]byte{
				"token":  []byte("tok-value"),
				"sysTok": []byte("sys-value"),
			},
		}
		cred := &configsv1alpha1.Credential{
			Name:      "app-cred",
			Namespace: ns,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Files: []configsv1alpha1.CredentialFile{
						{
							DataRef:   configsv1alpha1.SecretKeyReference{Name: appSecretName, Key: "token"},
							MountPath: "/home/agent/.config//./app.json",
						},
						{
							DataRef:   configsv1alpha1.SecretKeyReference{Name: appSecretName, Key: "sysTok"},
							MountPath: "/etc/tool//./token",
						},
					},
				},
			},
		}

		resolved, err := ResolveWorkspaceCredentials(
			t.Context(), newCredentialTestClient(t, secret, cred),
			ns,
			nil,
			[]workspacesv1alpha1.LocalReference{{Name: "app-cred"}},
			linuxRuntime,
		)
		require.NoError(t, err)
		require.NotNil(t, resolved.Staging)
		require.Len(t, resolved.Staging.Files, 1)
		assert.Equal(t, "/home/agent/.config/app.json", resolved.Staging.Files[0].Target)
		require.Len(t, resolved.Mounts, 1)
		assert.Equal(t, "/etc/tool/token", resolved.Mounts[0].MountPath)
	})

	t.Run("detects conflict when two ProcessCredentials clean to the same Linux path", func(t *testing.T) {
		t.Parallel()

		const dupSecretName = "dup-secret"

		secret := &corev1.Secret{
			Name:      dupSecretName,
			Namespace: ns,
			Data:      map[string][]byte{"a": []byte("1"), "b": []byte("2")},
		}
		credA := &configsv1alpha1.Credential{
			Name:      "dup-a",
			Namespace: ns,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Files: []configsv1alpha1.CredentialFile{
						{DataRef: configsv1alpha1.SecretKeyReference{Name: dupSecretName, Key: "a"}, MountPath: "/home/agent/.netrc"},
					},
				},
			},
		}
		credB := &configsv1alpha1.Credential{
			Name:      "dup-b",
			Namespace: ns,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Files: []configsv1alpha1.CredentialFile{
						{DataRef: configsv1alpha1.SecretKeyReference{Name: dupSecretName, Key: "b"}, MountPath: "/home/agent/./.netrc"},
					},
				},
			},
		}

		_, err := ResolveWorkspaceCredentials(
			t.Context(), newCredentialTestClient(t, secret, credA, credB),
			ns,
			nil,
			[]workspacesv1alpha1.LocalReference{{Name: "dup-a"}, {Name: "dup-b"}},
			linuxRuntime,
		)
		condErr, ok := stderrors.AsType[*conditions.BlockedError](err)
		require.True(t, ok)
		assert.Equal(t, ReasonCredentialConflict, condErr.Reason)
	})

	t.Run("rejects root mount path on Linux", func(t *testing.T) {
		t.Parallel()

		secret := &corev1.Secret{
			Name:      "root-secret",
			Namespace: ns,
			Data:      map[string][]byte{"a": []byte("1")},
		}
		cred := &configsv1alpha1.Credential{
			Name:      "root-cred",
			Namespace: ns,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Files: []configsv1alpha1.CredentialFile{
						{DataRef: configsv1alpha1.SecretKeyReference{Name: "root-secret", Key: "a"}, MountPath: "/.."},
					},
				},
			},
		}

		_, err := ResolveWorkspaceCredentials(
			t.Context(), newCredentialTestClient(t, secret, cred),
			ns,
			nil,
			[]workspacesv1alpha1.LocalReference{{Name: "root-cred"}},
			linuxRuntime,
		)
		condErr, ok := stderrors.AsType[*conditions.BlockedError](err)
		require.True(t, ok)
		assert.Equal(t, ReasonInvalidCredential, condErr.Reason)
	})

	t.Run("detects conflict between staged SSH config fragments and ProcessCredential targeting ssh config or fragment path", func(t *testing.T) {
		t.Parallel()

		const (
			sshSecretName   = "ssh-secret"
			privateKeyEntry = "privateKey"
			knownHostsEntry = "knownHosts"
			sshConfigEntry  = "sshConfig"
			botSSHName      = "bot-ssh"
			procConfigName  = "proc-ssh-config"
			procFragName    = "proc-ssh-frag"
		)

		secret := &corev1.Secret{
			Name:      sshSecretName,
			Namespace: ns,
			Data: map[string][]byte{
				privateKeyEntry: []byte("PRIVATE"),
				knownHostsEntry: []byte("KNOWN_HOSTS"),
				sshConfigEntry:  []byte("Host *"),
			},
		}
		sshCred := &configsv1alpha1.Credential{
			Name:      botSSHName,
			Namespace: ns,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeSSHPrivateKey,
				SSHPrivateKey: &configsv1alpha1.SSHPrivateKeyCredential{
					PrivateKeyRef: configsv1alpha1.SecretKeyReference{Name: sshSecretName, Key: privateKeyEntry},
					KnownHostsRef: configsv1alpha1.SecretKeyReference{Name: sshSecretName, Key: knownHostsEntry},
					Config:        "Host github.com\n  IdentityFile ${identityFile}",
				},
			},
		}
		sshCred2 := &configsv1alpha1.Credential{
			Name:      "deploy-ssh",
			Namespace: ns,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeSSHPrivateKey,
				SSHPrivateKey: &configsv1alpha1.SSHPrivateKeyCredential{
					PrivateKeyRef: configsv1alpha1.SecretKeyReference{Name: sshSecretName, Key: privateKeyEntry},
					KnownHostsRef: configsv1alpha1.SecretKeyReference{Name: sshSecretName, Key: knownHostsEntry},
					Config:        "Host gitlab.com\n  IdentityFile ${identityFile}",
				},
			},
		}
		procSSHConfig := &configsv1alpha1.Credential{
			Name:      procConfigName,
			Namespace: ns,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Files: []configsv1alpha1.CredentialFile{
						{DataRef: configsv1alpha1.SecretKeyReference{Name: sshSecretName, Key: sshConfigEntry}, MountPath: "/home/agent/.ssh/./config"},
					},
				},
			},
		}
		procFragment := &configsv1alpha1.Credential{
			Name:      procFragName,
			Namespace: ns,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Files: []configsv1alpha1.CredentialFile{
						{DataRef: configsv1alpha1.SecretKeyReference{Name: sshSecretName, Key: sshConfigEntry}, MountPath: "/home/agent/.ssh/config.d//rc_workspace_bot-ssh.conf"},
					},
				},
			},
		}

		// Two SSHPrivateKey credentials with Config must still coexist cleanly.
		both, err := ResolveWorkspaceCredentials(
			t.Context(), newCredentialTestClient(t, secret, sshCred, sshCred2),
			ns,
			nil,
			[]workspacesv1alpha1.LocalReference{{Name: botSSHName}, {Name: "deploy-ssh"}},
			linuxRuntime,
		)
		require.NoError(t, err)
		require.NotNil(t, both.Staging)
		require.Len(t, both.Staging.SSHFragments, 2)

		// ProcessCredential -> ~/.ssh/config conflicts regardless of reference order.
		for _, order := range [][]workspacesv1alpha1.LocalReference{
			{{Name: botSSHName}, {Name: procConfigName}},
			{{Name: procConfigName}, {Name: botSSHName}},
		} {
			_, err := ResolveWorkspaceCredentials(
				t.Context(), newCredentialTestClient(t, secret, sshCred, procSSHConfig),
				ns,
				nil,
				order,
				linuxRuntime,
			)
			condErr, ok := stderrors.AsType[*conditions.BlockedError](err)
			require.True(t, ok, "expected conflict for order %+v, got %v", order, err)
			assert.Equal(t, ReasonCredentialConflict, condErr.Reason)
		}

		// ProcessCredential -> ~/.ssh/config.d/rc_workspace_<name>.conf conflicts regardless of reference order.
		for _, order := range [][]workspacesv1alpha1.LocalReference{
			{{Name: botSSHName}, {Name: procFragName}},
			{{Name: procFragName}, {Name: botSSHName}},
		} {
			_, err := ResolveWorkspaceCredentials(
				t.Context(), newCredentialTestClient(t, secret, sshCred, procFragment),
				ns,
				nil,
				order,
				linuxRuntime,
			)
			condErr, ok := stderrors.AsType[*conditions.BlockedError](err)
			require.True(t, ok, "expected conflict for order %+v, got %v", order, err)
			assert.Equal(t, ReasonCredentialConflict, condErr.Reason)
		}
	})
}
