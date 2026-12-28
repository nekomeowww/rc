# A Go toolchain with proto and mise {#example-go-toolchain}

Pin one <TechGo /> release alongside matching linters (`golangci-lint`, `buf`) in a shared `go` <RcPrefixEnvironment /> so every Go <RcWorkspace /> builds and lints identically. This recipe combines a `proto` overlay for Go with a `mise` overlay for CLI tooling.

## Prerequisites {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass">
<Prerequisite title="rcctl reaches the namespace" command="rcctl -n <namespace> env list">

Ensure <Rcctl /> is installed and your kubeconfig points at the target cluster. See [Command Line Interface](../../cli/README.md#install).

</Prerequisite>
<Prerequisite title="A StorageClass that can clone volumes" command="kubectl get storageclass">

Use a <KubernetesStorageClass /> backed by a <KubernetesCSI>CSI driver</KubernetesCSI> that supports <KubernetesCSIVolumeClone>volume cloning</KubernetesCSIVolumeClone> (pass it via `--storage-class` or set it as default; Kind's `standard` class cannot clone). See [StorageClass requirements](../../operate/storage-volumes.md#storageclass-requirements).

</Prerequisite>
<Prerequisite title="Build Pods can reach the package sources">

Each <RcEnvironmentBuild>environment build</RcEnvironmentBuild> downloads what the <RcEnvSpec /> declares (such as conda-forge packages or tool releases) from inside the cluster.

</Prerequisite>
</Prerequisites>

## Steps {#steps}

1. Write the <RcEnvSpec />. Each overlay installs into its own directory under `/opt/rc/envs/go`, and <RcActivation>activation</RcActivation> places both `bin` directories on `PATH`:

   ```yaml
   # go.envspec.yaml
   schemaVersion: envspec/v1
   platform:
     arch: amd64
   base:
     image: ghcr.io/nekomeowww/rc/runner:<version>
   overlays:
     - name: go
       kind: proto
       files:
         .prototools: |
           go = "1.23.4"
     - name: lint
       kind: mise
       files:
         mise.toml: |
           [tools]
           golangci-lint = "1.62.2"
           buf = "1.47.2"
   runtime:
     env:
       GOTOOLCHAIN:
         type: literal
         value: local
     pathPrepend:
       - /home/agent/go/bin
   ```

   - `GOTOOLCHAIN=local` prevents `go` from auto-downloading a newer toolchain when `go.mod` requests one, ensuring the pinned release runs.
   - Prefix directories are read-only inside <RcWorkspace>Workspaces</RcWorkspace>. Because `go install` writes to `GOPATH` (`~/go` in the writable home by default), prepending `/home/agent/go/bin` keeps user-installed binaries on `PATH`.

2. Create and build the <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment>:

   ```sh
   rcctl -n development env create go --scope Prefix --storage-class csi-hostpath-sc
   rcctl -n development env build go --file go.envspec.yaml --wait
   ```

3. Attach `go` as the default environment and verify the installed versions:

   ```sh
   rcctl -n development workspace create api \
     --env go --default-env go \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc

   rcctl -n development exec api -- go version
   rcctl -n development exec api -- golangci-lint --version
   rcctl -n development exec api -- buf --version
   ```

- **Upgrading Go:** Update `.prototools`, re-run `env build`, and create new Workspaces from the resulting <RcEnvironmentRevision>revision</RcEnvironmentRevision>.
- **Without a `mise` overlay:** You can declare the same tools directly under `userSpace.tools` with `toolManager: mise`; in a <RcPrefixEnvironment />, they install into `/opt/rc/envs/go/.tools`.

## Next steps {#next-steps}

- [Examples](README.md): the other environment recipes.
- [Attach environments to a Workspace](../use.md#attach-environments-to-a-workspace): how Workspaces mount and activate Environments.
- [EnvSpec reference](../../../reference/envspec.md): full schema for every field.
