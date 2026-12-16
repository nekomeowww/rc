# Use Cases

Task-focused guides for running common agent and developer workloads inside `rc` Workspaces.

- **[Run GUI Applications](run-gui-apps.md)** — Run Electron, GTK/Qt apps, headless browsers, and Computer Use / AUV capture workflows on a virtual Wayland display in Linux Workspaces.
- **[Connect to Workspaces](../connect/README.md)** ([E2B](../connect/e2b.md) · [OpenSandbox](../connect/opensandbox.md)) — Enable `spec.dataPlane`, deploy `rc-data-plane-gateway`, and connect external agent SDKs (`e2b` `envd`, `@alibaba-group/opensandbox` `execd`, or plain HTTP/Connect clients).
- **[Workspace Environments](../environments.md)** — Define reusable `WorkspaceEnvironment` specs, record interactive edit sessions, layer Home and Prefix environments, and switch toolchains with `enva shell` / `enva run`.

## Related guides

- **CLI workflows**: See [Using `rcctl`](../connect/rcctl.md) for day-to-day Git mirrors, Worktrees, Workspaces, and supervised processes.
- **Platform targets**: Need native macOS or Windows Workspaces? See [Deployment Targets](../deployment/README.md#5-are-you-in-a-private-registry-or-adding-macos--windows-nodes).
