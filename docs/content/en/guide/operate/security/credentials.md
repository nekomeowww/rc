# Credentials

This page explains how rc stores credentials, how they reach a <RcWorkspace /> or a process, how they are scoped, and how to rotate and revoke them.

rc never holds credential material itself. A credential is a <Kubernetes /> <KubernetesSecret />, and rc keeps a small <KubernetesCRD>custom resource</KubernetesCRD> that points at one key of that Secret and says how to present it. There are two kinds:

- A **<RcCredential />** is a generic credential, such as a <TechGit /> token, an <TechSSH /> key, or a file a tool reads. Its **Credential Type** says how a consumer presents it to a remote system.
- An **<RcAgentCredential />** is the credential file of one coding agent, such as a Codex `auth.json`. Its **Agent Type** decides the file format and where it goes.

Both are in the `configs.rc.ayaka.io/v1alpha1` API group, are namespaced, and can only refer to Secrets in their own <KubernetesNamespace>namespace</KubernetesNamespace>. The terms are defined in [Terms and Concepts](../../../../../TERMS_AND_CONCEPTS.md#remote-credentials).

## Credential types

| `spec.type` | Field | What it references | Used by |
| --- | --- | --- | --- |
| `SSHPrivateKey` | `sshPrivateKey` | `privateKeyRef`, `knownHostsRef`, and an optional non-secret <TechSSH>OpenSSH</TechSSH> `config` fragment | <RcRepository>Repositories</RcRepository>, <RcWorkspace>Workspaces</RcWorkspace>, processes |
| `HTTPBasicAuth` | `httpBasicAuth` | A literal `username` and a `passwordRef` | Repositories, processes |
| `HTTPBearerToken` | `httpBearerToken` | A `tokenRef` | Repositories, processes |
| `HTTPHeaders` | `httpHeaders` | One or more `headers`, each a `name` and a `valueRef` | Repositories, processes |
| `Process` | `process` | `files` (a `dataRef` and an absolute `mountPath`) and `envs` (literal, non-secret `name` and `value`) | Workspaces, processes |

Exactly the field that matches `type` must be set. The <KubernetesCRD /> rejects anything else. Every `...Ref` is a Secret Key Reference: `name` and `key` of a <KubernetesSecret /> in the same <KubernetesNamespace>namespace</KubernetesNamespace>. Source: [`apis/kubernetes/configs/v1alpha1/credential_types.go`](../../../../../../apis/kubernetes/configs/v1alpha1/credential_types.go).

The only Agent Type today is `codex`. Source: [`agentcredential_types.go`](../../../../../../apis/kubernetes/configs/v1alpha1/agentcredential_types.go).

## Create credentials with rcctl

`rcctl credentials import` creates or updates a <RcCredential /> or <RcAgentCredential /> and its <KubernetesSecret /> in the current <KubernetesNamespace>namespace</KubernetesNamespace>.

| Command | Creates |
| --- | --- |
| `rcctl credentials import --type github [--hostname github.com] [--name NAME]` | An `HTTPBasicAuth` Credential with username `git`, and a Secret `<name>-auth` (key `password`) that holds the token from `gh auth token`. The name defaults to the host name, such as `github-com`. |
| `rcctl credentials import --type agent --agent codex --file PATH` | An AgentCredential `codex` and a Secret `codex-auth` (key `auth.json`) with the file's contents. |
| `rcctl credentials import --type process --name NAME --file PATH --mount-path PATH [--env NAME=value ...]` | A `Process` Credential and a Secret `<name>-file` (key `data`). The file is exposed at `--mount-path`. Each `--env` adds a literal variable. |

```sh
rcctl -n example-team credentials import --type github
rcctl -n example-team credentials import --type agent --agent codex --file "$HOME/.codex/auth.json"
rcctl -n example-team credentials import --type process --name tool-config \
  --file ./credentials.json \
  --mount-path /home/agent/.tool/credentials.json
```

The Secrets that `rcctl` creates are owned by their Credential, so deleting the Credential also deletes the Secret. Source: [`internal/rcctl/client/credentials/`](../../../../../../internal/rcctl/client/credentials/).

> [!WARNING]
> `--env` values are stored in the Credential spec, not in a Secret. Never put a secret in `--env` or in `process.envs`. Put secret values in a file instead.

## Create credentials with YAML

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: deploy-key
  namespace: example-team
type: Opaque
stringData:
  id_ed25519: |
    -----BEGIN OPENSSH PRIVATE KEY-----
    ...
  known_hosts: |
    git.example.com ssh-ed25519 AAAA...
---
apiVersion: configs.rc.ayaka.io/v1alpha1
kind: Credential
metadata:
  name: git-example
  namespace: example-team
spec:
  type: SSHPrivateKey
  sshPrivateKey:
    privateKeyRef:
      name: deploy-key
      key: id_ed25519
    knownHostsRef:
      name: deploy-key
      key: known_hosts
```

See also [`config/samples/configs_v1alpha1_credential.yaml`](../../../../../../config/samples/configs_v1alpha1_credential.yaml) and [`configs_v1alpha1_agentcredential.yaml`](../../../../../../config/samples/configs_v1alpha1_agentcredential.yaml).

## Check that a credential is ready

The <RcCredential /> and <RcAgentCredential /> controllers report two conditions:

| Condition | Reasons | Meaning |
| --- | --- | --- |
| `SecretsReady` | `SecretsFound`, `SecretNotFound`, `SecretKeyNotFound`, `SecretNotLabeled`, `SecretLabeled` | Every referenced <KubernetesSecret /> exists, holds the key, and has the cache label. |
| `Ready` | `Ready` | Derived from `SecretsReady`. |

The manager caches only Secrets with the label `rc.ayaka.io/secret-consumer`. The controller adds that label to every Secret a Credential references, so you do not need to set it yourself. It never removes the label. Source: [`internal/controllers/configs/secretsready/phase.go`](../../../../../../internal/controllers/configs/secretsready/phase.go) and [Labels & Annotations](../../../reference/labels-and-annotations.md).

```sh
kubectl -n example-team get credentials.configs.rc.ayaka.io git-example \
  -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}'
```

## How a credential reaches its consumer

There are three consumers, and each one gets the credential in a different way.

### A Repository

`Repository.spec.remote.credentialRef` names a <RcCredential />. `rcctl repo clone URL --credential-ref NAME` sets it. The controller reads the Credential when it creates a checkout <KubernetesJob /> and mounts only the referenced <KubernetesSecret /> keys into that Job, read-only, mode `0400`, under `/run/rc/credentials/`. <TechGit /> gets them through a credential helper (`HTTPBasicAuth`), an `http.extraHeader` (`HTTPBearerToken`, `HTTPHeaders`), or `GIT_SSH_COMMAND` (`SSHPrivateKey`), all set through environment variables of the Job rather than a Git configuration file. A `Process` Credential is not supported for Repositories. Source: [`internal/objects/repositories/repository_checkout.go`](../../../../../../internal/objects/repositories/repository_checkout.go).

### A Workspace

`Workspace.spec.credentialRefs` and `spec.agentCredentialRefs` list what the <RcWorkspace /> may use. `rcctl workspace create --credential NAME --agent-credential NAME` sets them. Some of them are also mounted into the runtime <KubernetesPod /> for every process ([`internal/objects/workspaces/credentials_resolve.go`](../../../../../../internal/objects/workspaces/credentials_resolve.go)):

| Referenced kind | What the Pod gets |
| --- | --- |
| <RcAgentCredential /> | The first one of each Agent Type, mounted at the agent's native path (for Codex, `<home>/.codex/auth.json`). Later ones of the same type are not mounted. |
| `Process` Credential | Each file at its `mountPath`, and each literal env variable in the container environment. |
| `SSHPrivateKey` Credential | The key at `<home>/.ssh/<credential name>` and the known hosts at `<home>/.ssh/<credential name>.known_hosts`. |
| `HTTPBasicAuth`, `HTTPBearerToken`, `HTTPHeaders` | Nothing at Pod level. A process gets them only when it selects them. |

These files are read-only <KubernetesSecret /> volume mounts with mode `0600`. They are mounted over the home path, not copied into the home volume. If two Credentials claim the same path, or two `Process` Credentials set one variable to different values, the Workspace is blocked with reason `CredentialConflict`. A missing Credential, AgentCredential, Secret, or key blocks it with `CredentialNotFound`, `AgentCredentialNotFound`, `SecretNotFound`, or `SecretKeyNotFound`.

### A process

A <RcWorkspaceExec /> selects <RcCredential>Credentials</RcCredential> for one process with `spec.credentialRefs` and one <RcAgentCredential /> with `spec.agentCredentialRef`. `rcctl exec --credential NAME` and `rcctl run --credential NAME` set them. There is no flag that exposes every Credential.

A process can select only a Credential or AgentCredential that its <RcWorkspace /> lists. Otherwise it fails to start. Source: [`internal/controllers/workspaces/exec/process_credentials.go`](../../../../../../internal/controllers/workspaces/exec/process_credentials.go).

When the process starts, the controller reads the <KubernetesSecret /> values and hands them to `rc-kube`. `rc-kube` writes them under `/run/rc/credentials/<credential name>/`, which on <TechLinux /> is a memory-backed volume, and sets `RC_CREDENTIALS_DIR=/run/rc/credentials` in the process environment:

| Type | Files under `/run/rc/credentials/<name>/` |
| --- | --- |
| `SSHPrivateKey` | `id`, `known_hosts`. A `config` fragment is rendered to `~/.ssh/config.d/rc-<name>.conf`, with `${identityFile}` and `${knownHostsFile}` replaced by these paths, and included from `~/.ssh/config`. |
| `HTTPBasicAuth` | `username`, `password` |
| `HTTPBearerToken` | `token` |
| `HTTPHeaders` | One file per header, named after the header |
| `Process` | Each file is exposed at its `mountPath`. Each env variable is added to the process environment; a variable the process sets explicitly wins. |

The selected AgentCredential is exposed inside that agent's home, for Codex through a separate `CODEX_HOME` per AgentCredential. Rendered <TechSSH /> fragments, keys, and known-hosts files exist only while at least one process uses the Credential. Source: [Workspace runtime design, "Credentials and Agent homes"](../../../../../design/workspace-runtime.md#credentials-and-agent-homes).

> [!IMPORTANT]
> Per-process selection limits which files a process sees by default. It is not isolation: see [What is the trust boundary?](README.md#what-is-the-trust-boundary)

## Scope

- **<KubernetesNamespace>Namespace</KubernetesNamespace>.** A <RcCredential /> can only refer to <KubernetesSecret>Secrets</KubernetesSecret> in its own namespace, and only objects in the same namespace can refer to it.
- **Workspace.** A <RcWorkspace /> uses only the Credentials and <RcAgentCredential>AgentCredentials</RcAgentCredential> it lists.
- **Process.** A process gets only what it selects, from the Workspace's list.
- **Environments.** A process in a <RcWorkspaceEnvironment /> <RcEnvironmentDraft>draft</RcEnvironmentDraft> may use a Credential for that operation, but `rcctl env commit` does not copy credential files into the environment. rc does not scan committed files, so a command that copies a token into the home directory makes it part of the environment.
- **Kubernetes access.** The default `rc-workspace` Role can `get` and `list` Credentials and AgentCredentials and `create` Secrets, but cannot read Secrets. A process with <KubernetesPod /> exec can still reach Secrets that are mounted in other Pods of the namespace. See [Security Model](README.md#what-can-a-workspace-reach).

## Rotate a credential

Update the value in the <KubernetesSecret />. When it takes effect depends on the consumer:

| Consumer | When the new value is used |
| --- | --- |
| <RcRepository /> | The next checkout or sync <KubernetesJob />. |
| A process that selects the <RcCredential /> | The next process start. Running processes keep the value they started with. |
| A <RcWorkspace />-level mount | The next runtime <KubernetesPod />. These files are `subPath` mounts, and <Kubernetes /> does not update a `subPath` mount when its Secret changes ([Kubernetes Secrets documentation](https://kubernetes.io/docs/concepts/configuration/secret/)). Suspend and start the Workspace to pick up the new value. |
| <RcDatad /> access token | Immediately. The gateway reads the token Secret on each request. |

To point a Credential at a different Secret, edit its `...Ref` fields. The controller checks the new Secret and labels it.

## Revoke a credential

rc cannot revoke a token at the remote system. To revoke access:

1. Revoke or rotate the token at its issuer, for example in your <TechGit /> host. This is the only step that stops a copy that already leaked.
2. Remove the reference from each <RcWorkspace /> (`spec.credentialRefs` or `spec.agentCredentialRefs`). Adding or removing a projected source changes the <KubernetesPod /> topology, so the runtime Pod is replaced, as for other topology changes ([Workspace runtime design](../../../../../design/workspace-runtime.md)).
3. Delete the <RcCredential /> and its <KubernetesSecret />. Workspaces that still reference it are blocked with `CredentialNotFound`. New processes that select it fail to start.

### needy runner credentials

rc mints and revokes the credentials of [needy Actors](../../../configuration/components.md#needy-actors) itself:

- **Actor runners.** The manager mints a credential for each <RcActor>Actor's</RcActor> runner, with a lifetime of `maxRunDuration` plus a start grace. After the runner <KubernetesPod /> has ended, the manager revokes the credential through the <KubernetesNamespace>namespace's</KubernetesNamespace> needy daemon and records `workspaces.rc.ayaka.io/needy-credential-revoked: "true"` on the Actor. Deleting an Actor stops its run first and then revokes the credential. Source: [`internal/controllers/needy/actor/finalizer.go`](../../../../../../internal/controllers/needy/actor/finalizer.go).
- **Executor Workspaces.** The manager generates the runner credential of a `spec.needy.executor` <RcWorkspace /> into a <KubernetesSecret /> the Workspace owns, and gives the daemon only its hash.
- **The daemon admin client.** The manager keeps the daemon's static admin token in a Secret only it reads. The daemon gets only the hash.

## See also

- [Security Model](README.md)
- [Command Line Interface](../../cli/README.md)
- [Custom Resources: Credential](../../../reference/crds/configs/credential.md) and [AgentCredential](../../../reference/crds/configs/agent-credential.md)
- [Sandbox Gateway & mTLS](sandbox-gateway.md): the datad access token.
