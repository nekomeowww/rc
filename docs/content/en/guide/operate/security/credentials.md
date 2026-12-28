# Credentials

rc never stores credential material inside its own custom resources. Actual secrets stay in <Kubernetes /> <KubernetesSecret>Secrets</KubernetesSecret>, while small namespaced <KubernetesCRD>CRDs</KubernetesCRD> (`configs.rc.ayaka.io/v1alpha1`) reference specific Secret keys in the same <KubernetesNamespace>namespace</KubernetesNamespace> and declare how consumers present them:

- **<RcCredential />:** Generic remote credential (<TechGit /> token, <TechSSH /> key, or process config file); its `spec.type` defines delivery format.
- **<RcAgentCredential />:** Coding-agent auth file (such as Codex `auth.json`); its Agent Type determines format and mount path.

Term definitions: [Terms and Concepts](../../../../../TERMS_AND_CONCEPTS.md#remote-credentials).

## Credential types {#credential-types}

| `spec.type` | Field | References | Consumers |
| --- | --- | --- | --- |
| `SSHPrivateKey` | `sshPrivateKey` | `privateKeyRef`, `knownHostsRef`, optional non-secret <TechSSH>OpenSSH</TechSSH> `config` fragment | <RcRepository>Repositories</RcRepository>, <RcWorkspace>Workspaces</RcWorkspace>, processes |
| `HTTPBasicAuth` | `httpBasicAuth` | Literal `username` + `passwordRef` | Repositories, processes |
| `HTTPBearerToken` | `httpBearerToken` | `tokenRef` | Repositories, processes |
| `HTTPHeaders` | `httpHeaders` | One or more `headers` (`name` + `valueRef`) | Repositories, processes |
| `Process` | `process` | `files` (`dataRef` + absolute `mountPath`) and `envs` (literal non-secret `name` + `value`) | Workspaces, processes |

Exactly one field matching `spec.type` must be populated; the <KubernetesCRD /> rejects all other combinations. Every `*Ref` is a Secret Key Reference (`name` and `key` in the same <KubernetesNamespace>namespace</KubernetesNamespace>). Sources: [`credential_types.go`](../../../../../../apis/kubernetes/configs/v1alpha1/credential_types.go), [`agentcredential_types.go`](../../../../../../apis/kubernetes/configs/v1alpha1/agentcredential_types.go) (currently only Agent Type `codex`).

## Create credentials with rcctl {#create-credentials-with-rcctl}

`rcctl credentials import` creates or updates a <RcCredential /> or <RcAgentCredential /> along with its backing <KubernetesSecret /> in the current <KubernetesNamespace>namespace</KubernetesNamespace>.

| Command | Creates |
| --- | --- |
| `rcctl credentials import --type github [--hostname github.com] [--name NAME]` | `HTTPBasicAuth` Credential (`username: git`) + Secret `<name>-auth` (key `password`) populated from `gh auth token`; name defaults to hostname (e.g., `github-com`). |
| `rcctl credentials import --type agent --agent codex --file PATH` | AgentCredential `codex` + Secret `codex-auth` (key `auth.json`) with file contents. |
| `rcctl credentials import --type process --name NAME --file PATH --mount-path PATH [--env NAME=value ...]` | `Process` Credential + Secret `<name>-file` (key `data`) mounted at `--mount-path`; each `--env` adds a literal variable. |

```sh
rcctl -n example-team credentials import --type github
rcctl -n example-team credentials import --type agent --agent codex --file "$HOME/.codex/auth.json"
rcctl -n example-team credentials import --type process --name tool-config \
  --file ./credentials.json \
  --mount-path /home/agent/.tool/credentials.json
```

Secrets created by `rcctl` are owned by their Credential, so deleting the Credential garbage-collects its Secret ([`internal/rcctl/client/credentials/`](../../../../../../internal/rcctl/client/credentials/)).

> [!WARNING]
> `--env` values live in plaintext inside the Credential spec, not in a Secret. Never place secrets in `--env` or `process.envs`; store secret material in files instead.

## Create credentials with YAML {#create-credentials-with-yaml}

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

Samples: [`configs_v1alpha1_credential.yaml`](../../../../../../config/samples/configs_v1alpha1_credential.yaml), [`configs_v1alpha1_agentcredential.yaml`](../../../../../../config/samples/configs_v1alpha1_agentcredential.yaml).

## Check that a credential is ready {#check-that-a-credential-is-ready}

The <RcCredential /> and <RcAgentCredential /> controllers publish two conditions:

| Condition | Reasons | Meaning |
| --- | --- | --- |
| `SecretsReady` | `SecretsFound`, `SecretNotFound`, `SecretKeyNotFound`, `SecretNotLabeled`, `SecretLabeled` | Every referenced <KubernetesSecret /> exists, contains the key, and carries the cache label. |
| `Ready` | `Ready` | Derived from `SecretsReady`. |

The manager caches only Secrets carrying `rc.ayaka.io/secret-consumer`. The controller automatically adds (and never removes) that label on every referenced Secret ([`internal/controllers/configs/secretsready/phase.go`](../../../../../../internal/controllers/configs/secretsready/phase.go), [Labels & Annotations](../../../reference/labels-and-annotations.md)).

```sh
kubectl -n example-team get credentials.configs.rc.ayaka.io git-example \
  -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}'
```

## How a credential reaches its consumer {#how-a-credential-reaches-its-consumer}

Delivery mechanics differ across the three consumers:

### A Repository {#a-repository}

Set via `Repository.spec.remote.credentialRef` (`rcctl repo clone URL --credential-ref NAME`). When creating a checkout <KubernetesJob />, the controller mounts only the referenced <KubernetesSecret /> keys read-only (mode `0400`) under `/run/rc/credentials/`. <TechGit /> receives them via Job environment variables—never written into a Git config file:

- `HTTPBasicAuth`: Git credential helper
- `HTTPBearerToken`, `HTTPHeaders`: `http.extraHeader`
- `SSHPrivateKey`: `GIT_SSH_COMMAND`

`Process` Credentials are unsupported for Repositories ([`internal/objects/repositories/repository_checkout.go`](../../../../../../internal/objects/repositories/repository_checkout.go)).

### A Workspace {#a-workspace}

`Workspace.spec.credentialRefs` and `spec.agentCredentialRefs` (`rcctl workspace create --credential NAME --agent-credential NAME`) declare which credentials a <RcWorkspace /> may use. Pod-level mounts apply to every process ([`internal/objects/workspaces/credentials_resolve.go`](../../../../../../internal/objects/workspaces/credentials_resolve.go)):

| Referenced kind | Pod-level projection |
| --- | --- |
| <RcAgentCredential /> | First credential per Agent Type mounted at the agent's native path (Codex: `<home>/.codex/auth.json`); additional ones of the same type are not mounted at Pod level. |
| `Process` Credential | Files mounted at each `mountPath`; literal `envs` added to the container environment. |
| `SSHPrivateKey` Credential | Key at `<home>/.ssh/<credential name>`, known hosts at `<home>/.ssh/<credential name>.known_hosts`. |
| `HTTPBasicAuth`, `HTTPBearerToken`, `HTTPHeaders` | None at Pod level; injected only when selected by a process. |

Mounted files are read-only <KubernetesSecret /> volume projections (mode `0600`) overlaid onto the home path—never copied into the home volume. Conflicting paths or differing `Process` env values block the Workspace with `CredentialConflict`; missing references block with `CredentialNotFound`, `AgentCredentialNotFound`, `SecretNotFound`, or `SecretKeyNotFound`.

### A process {#a-process}

A <RcWorkspaceExec /> selects per-process <RcCredential>Credentials</RcCredential> (`spec.credentialRefs`) and one <RcAgentCredential /> (`spec.agentCredentialRef`), exposed via `rcctl exec --credential NAME` / `rcctl run --credential NAME`. There is no wildcard flag to expose all Credentials.

A process may only select credentials listed on its <RcWorkspace />; requesting unlisted credentials fails process start ([`internal/controllers/workspaces/exec/process_credentials.go`](../../../../../../internal/controllers/workspaces/exec/process_credentials.go)).

At process start, the controller passes <KubernetesSecret /> values to `rc-kube`, which writes them under `/run/rc/credentials/<credential name>/` (memory-backed on <TechLinux />) and sets `RC_CREDENTIALS_DIR=/run/rc/credentials`:

| Type | Files under `/run/rc/credentials/<name>/` |
| --- | --- |
| `SSHPrivateKey` | `id`, `known_hosts`; `config` fragment rendered to `~/.ssh/config.d/rc-<name>.conf` (substituting `${identityFile}` and `${knownHostsFile}`) and included from `~/.ssh/config`. |
| `HTTPBasicAuth` | `username`, `password` |
| `HTTPBearerToken` | `token` |
| `HTTPHeaders` | One file per header, named after the header |
| `Process` | Files exposed at `mountPath`; env variables merged into the process environment (explicit process env takes precedence). |

Selected AgentCredentials expose a dedicated agent home (for Codex, a per-AgentCredential `CODEX_HOME`). Rendered <TechSSH /> fragments, keys, and `known_hosts` persist only while at least one process holds the Credential ([Workspace runtime design, "Credentials and Agent homes"](../../../../../design/workspace-runtime.md#credentials-and-agent-homes)).

> [!IMPORTANT]
> Per-process selection limits default file visibility only—it is not a security boundary ([What is the trust boundary?](README.md#what-is-the-trust-boundary)).

## Scope {#scope}

- **<KubernetesNamespace>Namespace</KubernetesNamespace>:** Credentials can only reference <KubernetesSecret>Secrets</KubernetesSecret> in their own namespace and can only be referenced by same-namespace resources.
- **Workspace:** A <RcWorkspace /> may only consume Credentials and <RcAgentCredential>AgentCredentials</RcAgentCredential> listed in its spec.
- **Process:** A process receives only what it explicitly selects from the Workspace's allowlist.
- **Environments:** Processes inside a <RcWorkspaceEnvironment /> <RcEnvironmentDraft>draft</RcEnvironmentDraft> can use Credentials during the edit session; `rcctl env commit` does not copy mounted credential files into the environment, but rc does not scan committed files—a command that explicitly copies a token into the home directory will persist it in the committed environment.
- **Kubernetes RBAC:** The default `rc-workspace` Role grants `get`/`list` on Credentials and AgentCredentials and `create` on Secrets (no Secret read). However, `pods/exec` can still read Secrets mounted in sibling Pods ([Security Model](README.md#what-can-a-workspace-reach)).

## Rotate a credential {#rotate-a-credential}

Update the backing <KubernetesSecret />; propagation timing depends on the consumer:

| Consumer | When the rotated value takes effect |
| --- | --- |
| <RcRepository /> | Next checkout or sync <KubernetesJob />. |
| Per-process <RcCredential /> selection | Next process start (running processes keep their initial value). |
| <RcWorkspace />-level mount | Next runtime <KubernetesPod />—these use `subPath` mounts, which <Kubernetes /> never updates live ([Kubernetes Secrets documentation](https://kubernetes.io/docs/concepts/configuration/secret/)). Suspend and start the Workspace to pick up the new value. |
| <RcDatad /> access token | Immediately (the gateway reads the token Secret on every request). |

To switch a Credential to a different Secret, update its `*Ref` fields; the controller validates and labels the new Secret automatically.

## Revoke a credential {#revoke-a-credential}

rc cannot revoke tokens at upstream providers. Follow all three steps:

1. **Revoke at the issuer** (for example your <TechGit /> host)—this is the only step that invalidates an already-leaked copy.
2. **Remove references from <RcWorkspace>Workspaces</RcWorkspace>** (`spec.credentialRefs` / `spec.agentCredentialRefs`). Changing projected sources alters <KubernetesPod /> topology and replaces the runtime Pod ([Workspace runtime design](../../../../../design/workspace-runtime.md)).
3. **Delete the <RcCredential /> and <KubernetesSecret />.** Any Workspace still referencing it blocks with `CredentialNotFound`, and new processes selecting it fail to start.

### needy runner credentials {#needy-runner-credentials}

rc manages [needy Actor](../../../configuration/components.md#needy-actors) credentials automatically:

- **Actor runners:** The manager mints a per-<RcActor /> runner credential scoped to `maxRunDuration` plus a startup grace window. Once the runner <KubernetesPod /> exits, the manager revokes it through the <KubernetesNamespace>namespace</KubernetesNamespace> needy daemon and annotates the Actor with `workspaces.rc.ayaka.io/needy-credential-revoked: "true"`. Deleting an Actor stops its run before revoking ([`internal/controllers/needy/actor/finalizer.go`](../../../../../../internal/controllers/needy/actor/finalizer.go)).
- **Executor Workspaces:** For `spec.needy.executor` <RcWorkspace>Workspaces</RcWorkspace>, the manager stores the runner credential in a Workspace-owned <KubernetesSecret /> and passes only its hash to the daemon.
- **Daemon admin client:** The manager stores the static admin token in a manager-only Secret and passes only its hash to the daemon.

## See also {#see-also}

- [Security Model](README.md)
- [Command Line Interface](../../cli/README.md)
- [Custom Resources: Credential](../../../reference/crds/configs/credential.md) and [AgentCredential](../../../reference/crds/configs/agent-credential.md)
- [Sandbox Gateway & mTLS](sandbox-gateway.md): datad access tokens.
