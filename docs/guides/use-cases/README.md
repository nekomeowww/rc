# Use Cases

Task-focused guides for running common agent and developer workloads inside `rc` Workspaces.

| Use case | What it covers | Guide |
| --- | --- | --- |
| **GUI apps, Computer Use & headless browsers** | Run Electron, GTK/Qt apps, headless browsers, and Computer Use / AUV capture workflows on a virtual Wayland display in Linux Workspaces. | [Run GUI Applications](run-gui-apps.md) |
| **Sandbox SDKs (`e2b` / `opensandbox`)** | Enable `spec.dataPlane`, deploy the mTLS Data Plane Gateway, and connect external agent SDKs (`@alibaba-group/opensandbox` `execd`, `e2b` `envd`, or HTTP/Connect clients). | [Workspace Data Plane (`execd` & `envd`)](../data-plane.md) |
| **Multi-toolchain dev environments** | Define reusable `WorkspaceEnvironment` specs, record interactive edit sessions, layer Home and Prefix environments, and switch toolchains with `enva shell` / `enva run`. | [Workspace Environments](../environments.md) |

## Related guides

- **CLI workflows**: See [Using `rcctl`](../rcctl.md) for day-to-day Git mirrors, Worktrees, Workspaces, and supervised processes.
- **Platform targets**: Need native macOS or Windows Workspaces? See [Deployment Targets](../deployment/README.md#platform-targets-targets).
