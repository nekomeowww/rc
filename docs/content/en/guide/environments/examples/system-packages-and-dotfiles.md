# System packages and dotfiles in a Home environment {#example-system-packages-and-dotfiles}

Bake CLI utilities (`jq`, `ripgrep`, `tmux`) onto the <RcRunnerImage>runner image</RcRunnerImage> and seed personal dotfiles in a <RcHomeEnvironment /> so every new <RcWorkspace /> starts ready to work. Because `apt` modifies the root filesystem outside the home volume, `rc` persists system packages by capturing a derived image into an OCI registry you can push to.

## Prerequisites {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass">
<Prerequisite title="rcctl reaches the namespace" command="rcctl -n <namespace> env list">

Ensure <Rcctl /> is installed and your kubeconfig points at the target cluster. See [Command Line Interface](../../cli/README.md#install).

</Prerequisite>
<Prerequisite title="A StorageClass that can clone volumes" command="kubectl get storageclass">

Use a <KubernetesStorageClass /> backed by a <KubernetesCSI>CSI driver</KubernetesCSI> that supports <KubernetesCSIVolumeClone>volume cloning</KubernetesCSIVolumeClone> (pass it via `--storage-class` or set it as default; Kind's `standard` class cannot clone). See [StorageClass requirements](../../operate/storage-volumes.md#storageclass-requirements).

</Prerequisite>
<Prerequisite title="An OCI registry you can push to">

Captured system layers are pushed as images (for example `registry.example.com/envs/<name>`), so you need credentials with push access.

</Prerequisite>
<Prerequisite title="Build Pods can reach the package sources">

Each <RcEnvironmentBuild>environment build</RcEnvironmentBuild> downloads what the <RcEnvSpec /> declares (such as apt packages or dotfiles repositories) from inside the cluster.

</Prerequisite>
</Prerequisites>

## Steps {#steps}

1. Create a push <KubernetesSecret /> and the <RcHomeEnvironment />, then patch `spec.distribution.image` (`rcctl env create` has no flag for registry settings):

   ```sh
   kubectl -n development create secret docker-registry registry-push \
     --docker-server=registry.example.com \
     --docker-username=USER --docker-password=TOKEN

   rcctl -n development env create devbox \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc

   kubectl -n development patch workspaceenvironment devbox --type merge -p '{
     "spec": {"distribution": {"image": {
       "repository": "registry.example.com/envs/devbox",
       "pushSecretRef": {"name": "registry-push"}
     }}}
   }'
   ```

2. Write the <RcEnvSpec />. Keep `base.image` identical to the <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment>'s `--image`, since the capture layers on top of it:

   ```yaml
   # devbox.envspec.yaml
   schemaVersion: envspec/v1
   platform:
     arch: amd64
   base:
     image: ghcr.io/nekomeowww/rc/runner:<version>
   system:
     packageManager: apt
     packages:
       - jq
       - ripgrep
       - tmux
   userSpace:
     files:
       - path: ~/.tmux.conf
         content: |
           set -g mouse on
           set -g history-limit 50000
     setup:
       - name: dotfiles
         run: |
           git clone --depth 1 https://github.com/example/dotfiles ~/.dotfiles
           ~/.dotfiles/install.sh
         timeout: 5m
   runtime:
     env:
       EDITOR:
         type: literal
         value: vim
   ```

3. Build the environment. `rc` captures `system` into the OCI image first, then runs `userSpace` against the home volume:

   ```sh
   rcctl -n development env build devbox --file devbox.envspec.yaml --wait
   rcctl -n development env get devbox     # the revision lists its image
   ```

4. Create a <RcWorkspace /> from `devbox` and verify both the system packages and dotfiles:

   ```sh
   rcctl -n development workspace create mine --env devbox
   rcctl -n development exec mine -- sh -c 'jq --version && rg --version && ls -a ~/.dotfiles'
   ```

The Workspace boots the captured image with a <KubernetesCSIVolumeClone>volume clone</KubernetesCSIVolumeClone> of the home volume. For a private dotfiles repository, pass credentials into the setup step through a secret value (see [Values](../../../reference/envspec.md#values)).

## Next steps {#next-steps}

- [Examples](README.md): the other environment recipes.
- [Attach environments to a Workspace](../use.md#attach-environments-to-a-workspace): how Workspaces mount and activate Environments.
- [EnvSpec reference](../../../reference/envspec.md): full schema for every field.
