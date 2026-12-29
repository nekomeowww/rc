# skills

Installable Agent Skills for operating and using `rc` from coding agents.

## Install

Install with the [Skills CLI](https://www.skills.sh/docs) and pick the skills that match your workflow:

```sh
pnpm dlx skills add nekomeowww/rc
# or: npx skills add nekomeowww/rc
```

## Available skills

| Skill | When to use |
| --- | --- |
| [`use-rc`](use-rc/SKILL.md) | Day-to-day `rcctl` workflows: remote Workspaces, Git Worktrees, supervised processes, file copy, and diagnostics. |
| [`use-rcctl-for-environments`](use-rcctl-for-environments/SKILL.md) | Creating, building, editing, committing, and mounting `WorkspaceEnvironment` resources, and switching mounted Prefix toolchains with `enva`. |
| [`setup-rc`](setup-rc/SKILL.md) | Installing and bootstrapping `rc` on an existing Kubernetes cluster (including optional GitHub / Codex credentials). |
| [`setup-rc-locally`](setup-rc-locally/SKILL.md) | Spinning up a disposable local Kind cluster with CSI hostpath cloning for development or testing. |
| [`setup-lobehub-cli`](setup-lobehub-cli/SKILL.md) | Authenticating and running LobeHub CLI (`lh`) inside a persistent `rc` Workspace. |
| [`use-cloudflared-for-remote-access`](use-cloudflared-for-remote-access/SKILL.md) | Connecting through Cloudflare Access or managing requested Tunnel routes to a remote cluster. |
| [`use-op-for-secret-access`](use-op-for-secret-access/SKILL.md) | Reading authorized 1Password secrets with explicit account selection when provisioning credentials. |

## Hygiene

Keep cluster names, private endpoints, account mappings, and credential caches on the access device outside shared skills. See [`use-rc/references/local-access.md`](use-rc/references/local-access.md).
