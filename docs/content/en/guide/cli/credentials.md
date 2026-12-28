# `rcctl credentials` {#import-credentials}

Import <TechGit /> tokens, coding agent auth files, and custom process secrets into your <KubernetesNamespace>namespace</KubernetesNamespace>. Public repositories need no credentials; when you do import one, `rc` stores it as a namespaced <RcCredential /> backed by a <Kubernetes /> <KubernetesSecret />, and only projects it into processes that explicitly select it.

| Type | Creates | Use it with |
| --- | --- | --- |
| `--type github` | A Credential named after the host (such as `github-com`) | `repo clone --credential-ref` |
| `--type agent` | An <RcAgentCredential /> (`codex`) | `--agent-credential` on `workspace create`, `run`, and `exec` |
| `--type process` | A Credential projecting a file and environment variables | `--credential` on `workspace create`, `run`, and `exec` |

## GitHub credential {#github-credential}

Read your token directly from the GitHub CLI (`gh auth token`). Log in first, then import—pass `--hostname` for GitHub Enterprise:

```sh
gh auth login
rcctl -n development credentials import --type github
```

This creates a <RcCredential /> named `github-com`, which you can reference when cloning a private repository:

```sh
rcctl -n development repo clone https://github.com/OWNER/REPOSITORY.git \
  --name repository \
  --storage-class csi-hostpath-sc \
  --credential-ref github-com
```

## Agent credential {#agent-credential}

Import a coding agent's auth file into an <RcAgentCredential /> in the namespace (currently supports `codex`):

```sh
rcctl -n development credentials import --type agent --agent codex --file "$HOME/.codex/auth.json"
```

## Process credential {#process-credential}

Project any credential file—along with optional environment variables—only into processes that opt in with `--credential`:

```sh
rcctl -n development credentials import \
  --type process \
  --name tool-auth \
  --file ./credentials.json \
  --mount-path /home/agent/.tool/credentials.json \
  --env TOOL_HOME=/home/agent/.tool
```

## Next steps {#next-steps}

- [`rcctl credentials import` reference](../../reference/cli/rcctl.md#rcctl-credentials-import): every subcommand and flag.
- [Credentials](../operate/security/credentials.md): how credentials reach processes.
- [`rcctl repo`](repo.md): clone a private repository with a credential.
