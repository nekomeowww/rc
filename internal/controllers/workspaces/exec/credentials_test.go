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

package execctrl

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
)

func TestProcessCredential(t *testing.T) {
	t.Parallel()

	t.Run("projects files and environment variables independently", func(t *testing.T) {
		t.Parallel()

		const (
			credentialName = "tool-auth"
			mountPath      = "/home/agent/.tool/credentials.json"
		)

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)

		workspace := &workspacesv1alpha1.Workspace{
			Name:      testWorkspaceName,
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				CredentialRefs: []workspacesv1alpha1.LocalReference{
					{
						Name: credentialName,
					},
				},
			},
		}
		credential := &configsv1alpha1.Credential{
			Name:      credentialName,
			Namespace: testNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Files: []configsv1alpha1.CredentialFile{
						{
							DataRef: configsv1alpha1.SecretKeyReference{
								Name: "tool-auth-file",
								Key:  "data",
							},
							MountPath: mountPath,
						},
					},
					Envs: []configsv1alpha1.CredentialEnv{
						{
							Name:  "TOOL_HOME",
							Value: "/home/agent/.tool",
						},
					},
				},
			},
		}
		secret := &corev1.Secret{
			Name:      "tool-auth-file",
			Namespace: testNamespace,
			Data: map[string][]byte{
				"data": []byte("raw\x00credential"),
			},
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:      "tool-process",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				CredentialRefs: []workspacesv1alpha1.LocalReference{
					{
						Name: credentialName,
					},
				},
			},
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(workspace, credential, secret).
			Build()
		creds, err := resolveCredentials(ctx, startReaders{objects: kubeClient, secrets: kubeClient}, testNamespace, process, workspace)
		require.NoError(t, err)
		assert.Nil(t, creds.agentProfile)
		assert.Equal(t, []byte("raw\x00credential"), creds.files["credentials/"+credentialName+"/files/0"])
		assert.Equal(t, []processruntime.CredentialMount{
			{
				Source: "credentials/" + credentialName + "/files/0",
				Target: mountPath,
			},
		}, creds.mounts)
		assert.Equal(t, map[string]string{
			"TOOL_HOME": "/home/agent/.tool",
		}, creds.environment)
		assert.Empty(t, creds.sshConfigFragments)

		request, err := BuildStartRequest(ctx, process, &Target{
			Platform:              testRCPlatform(t),
			Credentials:           creds.files,
			Mounts:                creds.mounts,
			CredentialEnvironment: creds.environment,
		})
		require.NoError(t, err)
		assert.Equal(t, "/home/agent/.tool", request.Environment["TOOL_HOME"])
		assert.Equal(t, creds.mounts, request.CredentialMounts)
	})

	t.Run("projects native SSH configuration", func(t *testing.T) {
		t.Parallel()

		const credentialName = "github-ssh"

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)

		credential := &configsv1alpha1.Credential{
			Name:      credentialName,
			Namespace: testNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeSSHPrivateKey,
				SSHPrivateKey: &configsv1alpha1.SSHPrivateKeyCredential{
					PrivateKeyRef: configsv1alpha1.SecretKeyReference{
						Name: credentialName,
						Key:  "ssh-privatekey",
					},
					KnownHostsRef: configsv1alpha1.SecretKeyReference{
						Name: credentialName,
						Key:  "known_hosts",
					},
					Config: "Host github.com\n  User git\n  IdentityFile ${identityFile}\n  UserKnownHostsFile ${knownHostsFile}\n  IdentitiesOnly yes\n",
				},
			},
		}
		secret := &corev1.Secret{
			Name:      credentialName,
			Namespace: testNamespace,
			Data: map[string][]byte{
				"ssh-privatekey": []byte("private-key"),
				"known_hosts":    []byte("github.com ssh-ed25519 host-key"),
			},
		}
		workspace := &workspacesv1alpha1.Workspace{
			Name:      testWorkspaceName,
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				CredentialRefs: []workspacesv1alpha1.LocalReference{
					{
						Name: credentialName,
					},
				},
			},
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:      "ssh-process",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				CredentialRefs: []workspacesv1alpha1.LocalReference{
					{
						Name: credentialName,
					},
				},
			},
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(credential, secret).
			Build()
		creds, err := resolveCredentials(ctx, startReaders{objects: kubeClient, secrets: kubeClient}, testNamespace, process, workspace)
		require.NoError(t, err)
		assert.Equal(t, []byte("private-key"), creds.files["credentials/"+credentialName+"/id"])
		assert.Equal(t, []byte("github.com ssh-ed25519 host-key"), creds.files["credentials/"+credentialName+"/known_hosts"])
		assert.Empty(t, creds.mounts)
		assert.Empty(t, creds.environment)
		assert.Equal(t, credential.Spec.SSHPrivateKey.Config, creds.sshConfigFragments[credentialName])

		request, err := BuildStartRequest(ctx, process, &Target{
			Platform:           testRCPlatform(t),
			Credentials:        creds.files,
			SSHConfigFragments: creds.sshConfigFragments,
		})
		require.NoError(t, err)
		assert.Equal(t, creds.sshConfigFragments, request.SSHConfigFragments)
	})
}

func testRCPlatform(t *testing.T) rcplatform.Runtime {
	t.Helper()

	platform, err := rcplatform.Resolve(rcplatform.Target{})
	require.NoError(t, err)

	return platform
}
