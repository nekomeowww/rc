# Run GUI applications

You can run desktop apps—such as Electron applications or headless browsers—inside a <TechLinux /> <RcWorkspace /> and capture their screens with [AUV](https://github.com/moeru-ai/auv). This is well suited for GUI automation, browser testing, and Computer Use agents that need visual access to a display.

The Workspace runs a headless Wayland session: it requires no physical monitor and does not boot a full GNOME or KDE desktop. If you need native <TechWindows /> GUI workloads instead, see [Windows 11](../guide/deploy/targets/for-windows-11-cluster.md).

## How it works

The Wayland <RcRunnerImage>runner image</RcRunnerImage> brings up the following stack inside the <RcWorkspacePod />:

| Component | Role |
| --- | --- |
| `rc-kube` | Supervises the application processes |
| Sway | Provides a virtual Wayland display |
| PipeWire and WirePlumber | Carry the captured frames |
| `xdg-desktop-portal` | Exposes the screencast interface |
| [AUV](https://github.com/moeru-ai/auv) | Captures the display and stores images |

Every GUI application started through `rc-kube` shares the same Wayland, D-Bus, and PipeWire session—applications should connect to it directly rather than launching their own desktop session.

## Prerequisites {#prerequisites}

<Prerequisites>
<Prerequisite title="rc can create Workspaces and WorkspaceExecs" command="kubectl get crd workspaces.workspaces.rc.ayaka.io workspaceexecs.workspaces.rc.ayaka.io
kubectl -n <namespace> auth can-i create workspaces.workspaces.rc.ayaka.io
kubectl -n <namespace> auth can-i create workspaceexecs.workspaces.rc.ayaka.io" />
<Prerequisite title="Nodes offer nvidia.com/gpu" command="kubectl get nodes -o custom-columns=NAME:.metadata.name,GPU:.status.allocatable.nvidia\.com/gpu">

Your cluster provides GPU drivers and advertises the resource (see [GPUs](../guide/deploy/features/gpu.md)). For software rendering, skip this check and omit `nvidia.com/gpu` from the Workspace manifest; evaluate CPU-only performance and compatibility separately.

</Prerequisite>
<Prerequisite title="A runner image with Wayland and AUV" command="docker manifest inspect ghcr.io/nekomeowww/rc/runner-wayland:<version>">

Use an image such as `ghcr.io/nekomeowww/rc/runner-wayland:<version>` (`linux/amd64`). Make sure the <RcManager>controller</RcManager> can also pull its `rc-kube` image.

</Prerequisite>
<Prerequisite title="Private image: pull credentials" command="kubectl -n <namespace> get serviceaccount <serviceaccount> -o jsonpath='{.imagePullSecrets}'">

Cluster nodes trust your registry certificate, and the <RcWorkspace /> <KubernetesServiceAccount /> carries valid pull credentials.

</Prerequisite>
<Prerequisite title="The application runs on Wayland">

Your application supports native Wayland, or uses a Wayland backend through Electron, GTK, or Qt.

</Prerequisite>
</Prerequisites>

## Create a Workspace

Save the following manifest as `gui-workspace.yaml` and replace `<wayland-runner-image>` with your Wayland runner image:

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: gui-workspace
  namespace: development
spec:
  desiredState: Running
  image: "<wayland-runner-image>"
  storage:
    size: 20Gi
  resources:
    requests:
      cpu: 250m
      memory: 512Mi
      nvidia.com/gpu: "1"
    limits:
      cpu: "4"
      memory: 8Gi
      nvidia.com/gpu: "1"
```

Apply the manifest and wait for the <RcWorkspace /> to become `Ready`:

```sh
kubectl apply -f gui-workspace.yaml

kubectl -n development wait \
  --for=condition=Ready \
  workspace/gui-workspace \
  --timeout=5m
```

## Check the GUI runtime

Because the <RcWorkspace /> readiness probe does not yet verify the graphical stack, check the Wayland runtime directly once the Workspace is `Ready`:

```sh
kubectl -n development exec gui-workspace -c rc-kube -- rc-wayland-health
```

A passing check confirms that all four pieces are live:

- The `rc-kube` control socket
- The Wayland display socket
- PipeWire
- The Wayland screencast portal

If you requested a GPU, verify the device assignment as well:

```sh
kubectl -n development exec gui-workspace -c rc-kube -- \
  nvidia-smi --query-gpu=name,memory.total,driver_version --format=csv,noheader
```

## Install the application

You can install user-level dependencies onto the persistent home volume, or bake system libraries into a derived image.

### User-level dependencies

Anything that does not require root—such as <TechNodejs /> packages or Electron—belongs under `/home/agent`, which lives on the <RcWorkspace /> volume and persists across <RcWorkspacePod /> restarts. For example, to install Electron:

```sh
rcctl -n development exec gui-workspace -- \
  bash -lc '
    set -eu
    mkdir -p /home/agent/apps/my-electron-app
    cd /home/agent/apps/my-electron-app
    if ! test -f package.json; then npm init -y; fi
    npm install --save-exact electron@44.0.0
  '
```

Your application source code can also live in a <RcWorktree /> mounted into the Workspace.

### System dependencies

Workspaces run as a non-root user and cannot install `apt` packages at runtime, so layer any required system libraries into a derived image:

```dockerfile
FROM <wayland-runner-image>

USER root
RUN apt-get update \
    && apt-get install -y --no-install-recommends <application-packages> \
    && rm -rf /var/lib/apt/lists/*

COPY --chown=1000:1000 . /opt/gui-app

USER 1000:1000
```

> [!IMPORTANT]
> Keep the runner image's `RC_KUBE_INIT` program, s6 services, and Wayland environment intact. The <RcManager>controller</RcManager> injects `rc-kube`, and `RC_KUBE_INIT` starts it inside the s6 supervision tree. Launch your GUI application with a <RcWorkspaceExec /> (`rcctl exec`) instead of replacing the container's main process.

## Start the application

Launch a native Wayland application directly in the background:

```sh
rcctl -n development exec --detach gui-workspace -- \
  /opt/gui-app/bin/my-app
```

For Electron applications, start with the rendering flags validated for this runtime:

```sh
rcctl -n development exec --detach gui-workspace -- \
  bash -lc '
    cd /home/agent/apps/my-electron-app
    exec ./node_modules/.bin/electron \
      --no-sandbox \
      --ozone-platform=wayland \
      --use-gl=angle \
      --use-angle=gl \
      --ignore-gpu-blocklist \
      --enable-gpu-rasterization \
      .
  '
```

Because the command runs detached, the app keeps running inside the <RcWorkspace /> after your terminal exits. Inspect its status, stream logs, or stop it anytime:

```sh
rcctl -n development ps --workspace gui-workspace
rcctl -n development logs <process-id>
rcctl -n development stop <process-id>
```

Each <RcWorkspaceExec /> keeps a permanent execution record, so reusing a previous process identity will not relaunch the app—create a fresh WorkspaceExec whenever you restart an updated build.

## Capture the display with AUV

First, inspect the virtual displays exposed in the Workspace:

```sh
rcctl -n development exec gui-workspace -- \
  auv invoke display.list --json
```

By default, the runtime provides one `1280x720` virtual display. Capture a frame from it:

```sh
rcctl -n development exec gui-workspace -- \
  auv invoke display.capture \
    --store-root /home/agent/auv-runs \
    --json
```

The JSON output includes:

- Display name and resolution
- Capture backend (Wayland portal and PipeWire)
- Image format
- Output file path inside the <RcWorkspace />

Because `rcctl exec` returns the metadata rather than the image bytes, pull the file to your local machine using the path AUV reported:

```sh
rcctl -n development cp gui-workspace:/home/agent/auv-runs/<artifact-path>.png ./capture.png

# Or with kubectl:
kubectl -n development cp -c rc-kube \
  gui-workspace:/home/agent/auv-runs/<artifact-path>.png \
  ./capture.png
```

If you are driving the Workspace from an agent integration, you can read the saved image directly inside the Workspace without copying it out first.

## Stop the application or the Workspace

To stop only the GUI process, run `rcctl stop <process-id>` as shown in [Start the application](#start-the-application). When you are done with the GPU, stop the <RcWorkspace />:

```sh
rcctl -n development workspace stop gui-workspace
```

Stopping releases the <KubernetesPod /> and GPU while keeping `/home/agent` intact. Starting the Workspace later brings up a clean Wayland session:

```sh
rcctl -n development workspace start gui-workspace
```

## Troubleshooting

| Symptom | What to check |
| --- | --- |
| The <RcWorkspace /> is `Ready`, but the application cannot connect to Wayland | Run `rc-wayland-health` (see [Check the GUI runtime](#check-the-gui-runtime)). If it fails, inspect the Workspace container logs and verify that Sway, PipeWire, WirePlumber, and the screencast portal are all running. |
| Electron shows only a background or a black frame | Verify that Electron runs on native Wayland with the validated rendering flags: `--ozone-platform=wayland`, `--use-gl=angle`, and `--use-angle=gl`. Seeing the process in `nvidia-smi` is not sufficient—confirm the captured screenshot actually renders the window. |
| AUV creates a screencast session but receives no frames | Check that WirePlumber is running. PipeWire provides the media graph, while WirePlumber links the portal output to AUV's capture stream. |
| A private image cannot be pulled | Check both that cluster nodes trust your registry certificate and that the Workspace <KubernetesServiceAccount /> references valid image pull secrets. Note that `rc` omits `serviceAccountName` when ServiceAccount token mounting is disabled, so keep token mounting enabled for private images until those settings are decoupled. |
| Electron reports a sandbox error | The example launches Electron with `--no-sandbox`. <Kubernetes /> container security policies still apply, but Electron's internal Chromium sandbox is disabled—add an appropriate isolation layer before loading untrusted web content. |

## Next steps

- [Command Line Interface](../guide/cli/README.md): manage supervised processes and transfer files.
- [Support matrix](../guide/deploy/support-matrix.md): compare GUI and Computer Use support across platforms.
- [Isolation](../guide/operate/security/isolation.md): select the right runtime for untrusted workloads.
