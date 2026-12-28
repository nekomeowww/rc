# `rcctl credentials` {#import-credentials}

Public repositories need no <TechGit /> credential. Each <RcCredential>credential</RcCredential> is a namespaced rc
resource backed by a <Kubernetes /> <KubernetesSecret />. A process gets a credential only when
you select it.
([reference](../../reference/cli/rcctl.md#rcctl-credentials-import))

| Type | Creates | Use it with |
| --- | --- | --- |
| `--type github` | A Credential (named after the host, such as `github-com`) | `repo clone --credential-ref` |
| `--type agent` | An <RcAgentCredential /> (`codex`) | `--agent-credential` on `workspace create`, `run`, and `exec` |
| `--type process` | A Credential that projects a file and variables | `--credential` on `workspace create`, `run`, and `exec` |

## GitHub credential {#github-credential}

`rcctl` reads the token from the GitHub CLI (`gh auth token`). Log in first:

```sh
gh auth login
rcctl -n development credentials import --type github
```

This creates a <RcCredential /> named `github-com`. For GitHub Enterprise, pass
`--hostname`. Use the credential when you clone a private repository:

```sh
rcctl -n development repo clone https://github.com/OWNER/REPOSITORY.git \
  --name repository \
  --storage-class csi-hostpath-sc \
  --credential-ref github-com
```

## Agent credential {#agent-credential}

Import a coding agent's credential file. The supported agent is `codex`:

```sh
rcctl -n development credentials import --type agent --agent codex --file "$HOME/.codex/auth.json"
```

This creates an <RcAgentCredential /> named `codex` in the <KubernetesNamespace>namespace</KubernetesNamespace>.

## Process credential {#process-credential}

Project any credential file, and optional variables, into the processes that
select it:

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
