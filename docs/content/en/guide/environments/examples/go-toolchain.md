# A Go toolchain with proto and mise {#example-go-toolchain}

Goal: a `go` <RcPrefixEnvironment /> with a pinned <TechGo /> release from a `proto`
overlay, plus `golangci-lint` and `buf` from a `mise` overlay, so every
Go <RcWorkspace /> builds and lints with the same versions.

## Prerequisites {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass">
<Prerequisite title="rcctl reaches the namespace" command="rcctl -n <namespace> env list">

`rcctl` is installed and your kubeconfig points at the cluster. See [Command Line Interface](../../cli/README.md#install).

</Prerequisite>
<Prerequisite title="A StorageClass that can clone volumes" command="kubectl get storageclass">

A <KubernetesCSI>CSI driver</KubernetesCSI> must provision it. Pass it with `--storage-class`, or make it the default. Kind's `standard` class cannot clone. See [StorageClass requirements](../../operate/storage-volumes.md#storageclass-requirements).

</Prerequisite>
<Prerequisite title="Build Pods can reach the package sources">

A build downloads what the <RcEnvSpec /> names, such as conda-forge packages or tool releases, from inside the cluster.

</Prerequisite>
</Prerequisites>

## Steps {#steps}

1. Write the <RcEnvSpec />. Each overlay installs into its own directory under
   `/opt/rc/envs/go`, and <RcActivation>activation</RcActivation> puts its `bin` directories on `PATH`:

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

   - `GOTOOLCHAIN=local` stops `go` from downloading another toolchain when a
     `go.mod` asks for a newer one, so the pinned version is what runs.
   - The Prefix directory is read-only in <RcWorkspace>Workspaces</RcWorkspace>. `go install` writes to
     `GOPATH`, which defaults to `~/go` in the writable home, so
     `/home/agent/go/bin` goes on `PATH`.

2. Create and build the <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment>:

   ```sh
   rcctl -n development env create go --scope Prefix --storage-class csi-hostpath-sc
   rcctl -n development env build go --file go.envspec.yaml --wait
   ```

3. Attach it as the default and check the versions:

   ```sh
   rcctl -n development workspace create api \
     --env go --default-env go \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc

   rcctl -n development exec api -- go version
   rcctl -n development exec api -- golangci-lint --version
   rcctl -n development exec api -- buf --version
   ```

To bump Go, change `.prototools`, run `env build` again, and create new
Workspaces from the new <RcEnvironmentRevision>revision</RcEnvironmentRevision>. Instead of the `mise` overlay, you can list
the tools under `userSpace.tools` (with `toolManager: mise`).
In a <RcPrefixEnvironment /> they install into `/opt/rc/envs/go/.tools`.

## Next steps {#next-steps}

- [Examples](README.md): the other examples.
- [Attach environments to a Workspace](../use.md#attach-environments-to-a-workspace): how Workspaces use Environments.
- [EnvSpec reference](../../../reference/envspec.md): every field of the file.
