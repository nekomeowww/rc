# Run GUI applications

This page shows how to run a GUI application, such as an Electron app, in
a <TechLinux /> <RcWorkspace /> and capture its display with AUV.

Use it for desktop apps, headless browsers, and Computer Use agents that need
to see a screen. The Workspace runs a headless Wayland session: it needs no
physical display, and it does not provide a complete GNOME or KDE desktop.
For native <TechWindows /> GUI workloads, use
[Windows 11](../guide/deploy/targets/for-windows-11-cluster.md) instead.

## How it works

The Wayland <RcRunnerImage>runner image</RcRunnerImage> starts these components in the <RcWorkspacePod />:

| Component | Role |
| --- | --- |
| `rc-kube` | Supervises the application processes |
| Sway | Provides a virtual Wayland display |
| PipeWire and WirePlumber | Carry the captured frames |
| `xdg-desktop-portal` | Exposes the screencast interface |
| [AUV](https://github.com/moeru-ai/auv) | Captures the display and stores images |

GUI applications that `rc-kube` starts share one Wayland, D-Bus, and PipeWire
session. An application should not start its own desktop session.

## Prerequisites {#prerequisites}

<Prerequisites>
<Prerequisite title="rc can create Workspaces and WorkspaceExecs" command="kubectl get crd workspaces.workspaces.rc.ayaka.io workspaceexecs.workspaces.rc.ayaka.io
kubectl -n <namespace> auth can-i create workspaces.workspaces.rc.ayaka.io
kubectl -n <namespace> auth can-i create workspaceexecs.workspaces.rc.ayaka.io" />
<Prerequisite title="Nodes offer nvidia.com/gpu" command="kubectl get nodes -o custom-columns=NAME:.metadata.name,GPU:.status.allocatable.nvidia\.com/gpu">

The cluster provides GPU drivers and the resource. See [GPUs](../guide/deploy/features/gpu.md). For software rendering, skip this item and remove `nvidia.com/gpu` from the Workspace resources. Evaluate performance and compatibility without a GPU separately.

</Prerequisite>
<Prerequisite title="A runner image with Wayland and AUV" command="docker manifest inspect ghcr.io/nekomeowww/rc/runner-wayland:<version>">

Such as `ghcr.io/nekomeowww/rc/runner-wayland:<version>` (`linux/amd64`). The <RcManager>controller</RcManager> must also be able to pull its `rc-kube` image.

</Prerequisite>
<Prerequisite title="Private image: pull credentials" command="kubectl -n <namespace> get serviceaccount <serviceaccount> -o jsonpath='{.imagePullSecrets}'">

The nodes trust the registry certificate, and the <RcWorkspace /> <KubernetesServiceAccount /> has pull credentials.

</Prerequisite>
<Prerequisite title="The application runs on Wayland">

It supports native Wayland, or a Wayland backend provided by Electron, GTK, or Qt.

</Prerequisite>
</Prerequisites>

## Create a Workspace

Save this resource as `gui-workspace.yaml`. Replace the image placeholder with
the Wayland runner image:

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

Apply it and wait for the <RcWorkspace />:

```sh
kubectl apply -f gui-workspace.yaml

kubectl -n development wait \
  --for=condition=Ready \
  workspace/gui-workspace \
  --timeout=5m
```

## Check the GUI runtime

The <RcWorkspace /> readiness check does not cover the GUI yet. After the Workspace
is `Ready`, check the runtime yourself:

```sh
kubectl -n development exec gui-workspace -c rc-kube -- rc-wayland-health
```

A successful check confirms that these are available:

- the `rc-kube` socket;
- the Wayland display socket;
- PipeWire; and
- the Wayland screencast portal.

If the Workspace requested a GPU, check the assigned device:

```sh
kubectl -n development exec gui-workspace -c rc-kube -- \
  nvidia-smi --query-gpu=name,memory.total,driver_version --format=csv,noheader
```

## Install the application

Put the application's dependencies in the persistent home directory or in a
derived image.

### User-level dependencies

Install <TechNodejs /> packages, Electron, and other dependencies that do not need
root under `/home/agent`. This directory is on the <RcWorkspace /> volume and
survives <RcWorkspacePod /> restarts. For example, install Electron:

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

The application's source code can also live in a <RcWorktree /> mounted into the
Workspace.

### System dependencies

Add libraries that need `apt` to a derived image. Workspaces run as a
non-root user and cannot install system packages at runtime.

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
> The derived image must keep the runner's `RC_KUBE_INIT` program, s6
> services, and Wayland environment. The <RcManager>controller</RcManager> injects `rc-kube`, and
> the `RC_KUBE_INIT` program starts it inside the s6 supervision tree. Start
> the GUI application with a <RcWorkspaceExec /> (`rcctl exec`), not as the
> Workspace container's main process.

## Start the application

Start a native Wayland application directly:

```sh
rcctl -n development exec --detach gui-workspace -- \
  /opt/gui-app/bin/my-app
```

For Electron, use the rendering flags validated with this runtime:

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

`--detach` leaves the application running in the <RcWorkspace />. Inspect and manage
it with:

```sh
rcctl -n development ps --workspace gui-workspace
rcctl -n development logs <process-id>
rcctl -n development stop <process-id>
```

rc keeps the execution history of each <RcWorkspaceExec />. Reusing the same process
identity does not run the application again. Create a new WorkspaceExec to
start an updated application.

## Capture the display with AUV

List the virtual displays:

```sh
rcctl -n development exec gui-workspace -- \
  auv invoke display.list --json
```

The default runtime has one 1280x720 virtual display. Capture it:

```sh
rcctl -n development exec gui-workspace -- \
  auv invoke display.capture \
    --store-root /home/agent/auv-runs \
    --json
```

A successful result includes:

- the display name and size;
- the capture backend (the Wayland portal and PipeWire);
- the image format; and
- the path of the image inside the <RcWorkspace />.

`rcctl exec` returns the image's metadata and path, not the image. Copy it out
with the path that AUV returned:

```sh
rcctl -n development cp gui-workspace:/home/agent/auv-runs/<artifact-path>.png ./capture.png

# Or with kubectl:
kubectl -n development cp -c rc-kube \
  gui-workspace:/home/agent/auv-runs/<artifact-path>.png \
  ./capture.png
```

An agent integration can instead read the image in the Workspace and return
it directly.

## Stop the application or the Workspace

Stop one application with `rcctl stop <process-id>`, as in
[Start the application](#start-the-application). When you no longer need the
GPU, stop the <RcWorkspace />:

```sh
rcctl -n development workspace stop gui-workspace
```

Stopping the Workspace releases its <KubernetesPod /> and GPU, and keeps the `/home/agent`
volume. Starting it again creates a fresh Wayland session:

```sh
rcctl -n development workspace start gui-workspace
```

## Troubleshooting

| Symptom | What to check |
| --- | --- |
| The <RcWorkspace /> is `Ready`, but the application cannot connect to Wayland | Run `rc-wayland-health` (see [Check the GUI runtime](#check-the-gui-runtime)). If it fails, read the Workspace container logs and confirm that Sway, PipeWire, WirePlumber, and the screencast portal are running. |
| Electron shows only a background or a black frame | Confirm that Electron uses native Wayland and the validated rendering backend: `--ozone-platform=wayland`, `--use-gl=angle`, `--use-angle=gl`. A process listed in `nvidia-smi` is not enough evidence; check that the captured image contains the application window. |
| AUV creates a screencast session but receives no frames | Confirm that WirePlumber is running. PipeWire provides the media graph, and WirePlumber connects the portal output to the AUV capture stream. |
| A private image cannot be pulled | Check separately that the node trusts the registry certificate and that the Workspace <KubernetesServiceAccount /> references valid image pull credentials. rc omits `serviceAccountName` when ServiceAccount token mounting is disabled, so keep token mounting enabled for private images until these settings are separated. |
| Electron reports a sandbox error | The example starts Electron with `--no-sandbox`. The <Kubernetes /> container security policy still applies, but Electron's Chromium sandbox is off. Plan another isolation layer before you load untrusted web content. |

## Next steps

- [Command Line Interface](../guide/cli/README.md): manage processes and copy files.
- [Support matrix](../guide/deploy/support-matrix.md): GUI and Computer Use support per platform.
- [Isolation](../guide/operate/security/isolation.md): choose a runtime for untrusted workloads.
