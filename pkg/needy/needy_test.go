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

package needy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/nekomeowww/rc/pkg/needy/profile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testWorkspaceRunner = "ws-dev"
	testActorRunnerName = "actor-1"
	testAPIKeyEnv       = "API_KEY"
	testSecretValue     = "secret-val"
)

func TestComposeProfilePlacesEveryPart(t *testing.T) {
	t.Parallel()

	text := `extends: builtin:opencode
actor:
  workspace:
    from: "executor:ws:~/project"
executors:
  ws:
    driver: native
commands:
  - match: "**"
    to: ws
`
	composed, err := NewProfileFromString(
		text,
		WithActorRunner(testActorRunnerName),
		WithActorEnv(map[string]string{
			testAPIKeyEnv: testSecretValue,
		}),
		WithExecutors(map[string]ExecutorBinding{
			"ws":     {Runner: testWorkspaceRunner},
			"build":  {Runner: "ws-build"},
			"bridge": {Endpoint: "exec:nc 192.0.2.5 7788"},
		}),
	)
	require.NoError(t, err)

	decoded, err := profile.Decode([]byte(composed))
	require.NoError(t, err)
	require.NotNil(t, decoded.Extends)
	assert.Equal(t, "builtin:opencode", *decoded.Extends)
	assert.Equal(t, &profile.RunnerSelector{Name: testActorRunnerName}, decoded.Actor.Runner)
	assert.Equal(t, map[string]string{testAPIKeyEnv: testSecretValue}, decoded.Actor.Env)
	require.NotNil(t, decoded.Actor.Workspace, "the profile's own settings are kept")

	native := profile.ExecutorDriverNative

	assert.Equal(t, &profile.RunnerSelector{Name: testWorkspaceRunner}, decoded.Executors["ws"].Runner)
	assert.Nil(t, decoded.Executors["ws"].Endpoint)
	assert.Equal(t, &native, decoded.Executors["ws"].Driver)
	assert.Equal(t, &profile.RunnerSelector{Name: "ws-build"}, decoded.Executors["build"].Runner)
	assert.Equal(t, &native, decoded.Executors["build"].Driver, "a binding the profile does not name is native")
	assert.Nil(t, decoded.Executors["bridge"].Runner, "an endpoint executor must not set runner")
	require.NotNil(t, decoded.Executors["bridge"].Endpoint)
	assert.Equal(t, "exec:nc 192.0.2.5 7788", *decoded.Executors["bridge"].Endpoint)
	assert.Len(t, decoded.Commands, 1)
}

func TestComposeProfileBuiltin(t *testing.T) {
	t.Parallel()

	composed, err := NewProfileFromString(BuiltinProfile("codex"), WithActorRunner(testActorRunnerName))
	require.NoError(t, err)

	decoded, err := profile.Decode([]byte(composed))
	require.NoError(t, err)
	assert.Equal(t, "builtin:codex", *decoded.Extends)
	assert.Equal(t, &profile.RunnerSelector{Name: testActorRunnerName}, decoded.Actor.Runner)
	assert.Empty(t, decoded.Executors)

	withBinding, err := NewProfileFromString(
		BuiltinProfile("codex"),
		WithActorRunner(testActorRunnerName),
		WithExecutors(map[string]ExecutorBinding{
			"ws": {Runner: testWorkspaceRunner},
		}),
	)
	require.NoError(t, err)

	decodedWithBinding, err := profile.Decode([]byte(withBinding))
	require.NoError(t, err)
	assert.Equal(t, &profile.RunnerSelector{Name: testWorkspaceRunner}, decodedWithBinding.Executors["ws"].Runner)
}

func TestComposeProfileRefusesUnsafeProfiles(t *testing.T) {
	t.Parallel()

	const parent = "extends: builtin:opencode\n"

	cases := map[string]struct {
		text     string
		bindings map[string]ExecutorBinding
		message  string
	}{
		"actor runner": {
			text:    parent + "actor:\n  runner: somewhere\n",
			message: "actor.runner",
		},
		"actor runner by labels": {
			text:    parent + "actor:\n  runner: { labels: [kvm] }\n",
			message: "actor.runner",
		},
		"executor runner": {
			text:     parent + "executors:\n  ws:\n    runner: somewhere\n",
			bindings: map[string]ExecutorBinding{"ws": {Runner: testWorkspaceRunner}},
			message:  "executor ws sets runner",
		},
		"executor endpoint": {
			text:     parent + "executors:\n  ws:\n    endpoint: exec:sh\n",
			bindings: map[string]ExecutorBinding{"ws": {Endpoint: "exec:nc 192.0.2.5 7788"}},
			message:  "executor ws sets endpoint",
		},
		"unbound executor": {
			text:    parent + "executors:\n  ws:\n    driver: native\n",
			message: "executor ws is not bound",
		},
		"network services": {
			text:    parent + "actor:\n  network:\n    services:\n      api:\n        url: http://kubernetes.default.svc\n",
			message: "actor.network.services",
		},
		"unknown key": {
			text:    parent + "actor:\n  runnr: somewhere\n",
			message: "not valid",
		},
		"invalid YAML": {
			text:    "actor: {",
			message: "not valid",
		},
		"empty executor binding": {
			text:     parent,
			bindings: map[string]ExecutorBinding{"ws": {}},
			message:  "neither runner nor endpoint",
		},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := NewProfileFromString(
				test.text,
				WithActorRunner(testActorRunnerName),
				WithExecutors(test.bindings),
			)
			require.Error(t, err)
			assert.Contains(t, err.Error(), test.message)
		})
	}
}

func TestSecrets(t *testing.T) {
	t.Parallel()

	secret, err := NewSecret()
	require.NoError(t, err)
	assert.Len(t, secret, 43, "32 bytes in unpadded base64url")
	assert.True(t, IsSecret(secret))

	other, err := NewSecret()
	require.NoError(t, err)
	assert.NotEqual(t, secret, other)

	assert.False(t, IsSecret(""))
	assert.False(t, IsSecret(secret[:40]), "fewer than 32 bytes")

	prefixed := "needy-runner.ws-dev." + strings.Repeat("a", 64)
	assert.False(t, IsSecret(prefixed), "a prefixed credential is not a plain secret")

	sum := sha256.Sum256([]byte(secret))
	assert.Equal(t, "sha256:"+hex.EncodeToString(sum[:]), Hash(secret))
}

func TestMintedCredentials(t *testing.T) {
	t.Parallel()

	minted := "needy-runner.actor-1." + strings.Repeat("a", 64)
	assert.True(t, IsMintedCredential(minted, "actor-1"))
	assert.False(t, IsMintedCredential(minted, "actor"))
}

func TestDaemonAndRunnerCommands(t *testing.T) {
	t.Parallel()

	cli := NewCLI()

	daemon := cli.DaemonServe(
		WithDaemonListen("tcp://0.0.0.0:7400"),
		WithDaemonGatewayListen("tcp://0.0.0.0:7401"),
		WithDaemonRunnersFile("/files/runners.yaml"),
		WithDaemonClientsFile("/files/clients.yaml"),
		WithDaemonGatewayBlockCIDRs("10.0.0.0/8"),
	)
	assert.Equal(t, ImageExecutable+" daemon serve --listen tcp://0.0.0.0:7400 --gateway-listen tcp://0.0.0.0:7401 "+
		"--runners-file /files/runners.yaml --clients-file /files/clients.yaml --disable-host-files "+
		"--gateway-block-cidr 10.0.0.0/8", daemon.String())

	actor := cli.ActorRunner(
		WithActorAddress("tcp://daemon:7400"),
		WithActorGateway("tcp://daemon:7401"),
		WithActorCredentialFile("/credential"),
		WithActorWorkDir("/vm"),
	)
	assert.Equal(t, ImageExecutable+" runner serve --address tcp://daemon:7400 --credential-file /credential "+
		"--roles actor --ephemeral --gateway tcp://daemon:7401 --work-dir /vm", actor.String())

	executor := NewCLI(WithExecutable("/bin/needy")).ExecutorRunner(
		WithExecutorName("ws-dev"),
		WithExecutorAddress("tcp://daemon:7400"),
		WithExecutorCredentialEnv("CREDENTIAL"),
		WithExecutorActivityHook("touch"),
	)
	assert.Equal(t, "/bin/needy runner serve --address tcp://daemon:7400 --name ws-dev --credential-env CREDENTIAL "+
		"--roles executor --activity-hook touch", executor.String())

	execCmd := executor.ToExecCommand(context.Background())
	assert.Equal(t, executor.Args(), execCmd.Args)

	check := cli.DaemonCheck()
	assert.Equal(t, []string{ImageExecutable, "config", "context", "check", "local", "-q", "--timeout", "2s"}, check.Args())

	var nilCmd *Command
	assert.Nil(t, nilCmd.Args())
	assert.Nil(t, NewCommand("").Args())

	defaultCLI := NewCLI(WithExecutable(""))
	assert.Equal(t, ImageExecutable, defaultCLI.DaemonCheck().Args()[0])

	fullDaemon := cli.DaemonServe(
		WithDaemonStateDir("/var/lib/needy"),
		WithDaemonDataDir("/var/lib/needy-data"),
		WithDaemonSocket("/run/needy/daemon.sock"),
		WithDaemonListen("tcp://0.0.0.0:7400"),
		WithDaemonGatewayListen("tcp://0.0.0.0:7401"),
		WithDaemonRunnersFile("/files/runners.yaml"),
		WithDaemonClientsFile("/files/clients.yaml"),
		WithDaemonGatewayBlockCIDRs("10.0.0.0/8", "172.16.0.0/12"),
	)
	assert.Equal(t, []string{
		ImageExecutable,
		"daemon",
		cliServe,
		"--state-dir",
		"/var/lib/needy",
		"--data-dir",
		"/var/lib/needy-data",
		"--socket",
		"/run/needy/daemon.sock",
		"--listen",
		"tcp://0.0.0.0:7400",
		"--gateway-listen",
		"tcp://0.0.0.0:7401",
		"--runners-file",
		"/files/runners.yaml",
		"--clients-file",
		"/files/clients.yaml",
		"--disable-host-files",
		"--gateway-block-cidr",
		"10.0.0.0/8",
		"--gateway-block-cidr",
		"172.16.0.0/12",
	}, fullDaemon.Args())

	actorWithProxy := cli.ActorRunner(
		WithActorAddress("tcp://daemon:7400"),
		WithActorGateway("tcp://daemon:7401"),
		WithActorCredentialFile("/credential"),
		WithActorWorkDir("/vm"),
		WithActorUpstream("socks5h://203.0.113.10:1080"),
		WithActorUpstreamCredentialsFile("/etc/needy/proxy/credentials"),
	)
	assert.Equal(t, []string{
		ImageExecutable,
		cliRunner,
		cliServe,
		cliAddress,
		"tcp://daemon:7400",
		"--credential-file",
		"/credential",
		cliRoles,
		"actor",
		"--ephemeral",
		"--gateway",
		"tcp://daemon:7401",
		"--work-dir",
		"/vm",
		"--gateway-upstream",
		"socks5h://203.0.113.10:1080",
		"--gateway-upstream-credentials-file",
		"/etc/needy/proxy/credentials",
	}, actorWithProxy.Args())

	executorWithFileAndWorkDir := cli.ExecutorRunner(
		WithExecutorName("ws-dev"),
		WithExecutorAddress("tcp://daemon:7400"),
		WithExecutorCredentialFile("/etc/needy/credential"),
		WithExecutorWorkDir("/workspace"),
	)
	assert.Equal(t, []string{
		ImageExecutable,
		cliRunner,
		cliServe,
		cliAddress,
		"tcp://daemon:7400",
		"--name",
		"ws-dev",
		"--credential-file",
		"/etc/needy/credential",
		cliRoles,
		"executor",
		"--work-dir",
		"/workspace",
	}, executorWithFileAndWorkDir.Args())

	dialCmd := BridgeDialCommand("192.0.2.5", 7788)
	assert.Equal(t, []string{"node", "-e", BridgeDialScript, "192.0.2.5", "7788"}, dialCmd.Args())
}

func TestStaticClients(t *testing.T) {
	t.Parallel()

	token, err := NewSecret()
	require.NoError(t, err)

	data, err := ClientsFile([]StaticClient{
		{
			Name:      "rc-runs",
			Access:    AccessRuns,
			TokenHash: Hash(token),
		},
		{
			Name:      "rc-controller",
			Access:    AccessAdmin,
			TokenHash: Hash(token),
		},
	})
	require.NoError(t, err)
	assert.Equal(t,
		"clients:\n- access: admin\n  name: rc-controller\n  token_hash: "+Hash(token)+"\n"+
			"- access: runs\n  name: rc-runs\n  token_hash: "+Hash(token)+"\n",
		string(data),
	)

	empty, err := ClientsFile(nil)
	require.NoError(t, err)
	assert.Equal(t, "clients: []\n", string(empty))
}

func TestRunnersFileIsSorted(t *testing.T) {
	t.Parallel()

	data, err := RunnersFile([]StaticRunner{
		{
			Name:           "ws-b",
			CredentialHash: "sha256:b",
			Roles:          []Role{RoleExecutor},
		},
		{
			Name:           "ws-a",
			CredentialHash: "sha256:a",
			Roles:          []Role{RoleExecutor},
			Labels:         map[string]string{"example.com/workspace": "a"},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, `runners:
- credential_hash: sha256:a
  labels:
    example.com/workspace: a
  name: ws-a
  roles:
  - executor
- credential_hash: sha256:b
  name: ws-b
  roles:
  - executor
`, string(data))

	empty, err := RunnersFile(nil)
	require.NoError(t, err)
	assert.Equal(t, "runners: []\n", string(empty))
}
