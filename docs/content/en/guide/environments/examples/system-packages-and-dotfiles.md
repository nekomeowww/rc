# System packages and dotfiles in a Home environment {#example-system-packages-and-dotfiles}

Goal: a <RcHomeEnvironment /> that adds `jq`, `ripgrep`, and `tmux` to the <RcRunnerImage>runner
image</RcRunnerImage>, and sets up your dotfiles, so every <RcWorkspace /> made from it starts
ready to work.

System packages change the root filesystem, which a volume does not hold. rc
keeps them by capturing an image, so this <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> needs an OCI registry
you can push to.

## Prerequisites {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass">
<Prerequisite title="rcctl reaches the namespace" command="rcctl -n <namespace> env list">

`rcctl` is installed and your kubeconfig points at the cluster. See [Command Line Interface](../../cli/README.md#install).

</Prerequisite>
<Prerequisite title="A StorageClass that can clone volumes" command="kubectl get storageclass">

A <KubernetesCSI>CSI driver</KubernetesCSI> must provision it. Pass it with `--storage-class`, or make it the default. Kind's `standard` class cannot clone. See [StorageClass requirements](../../operate/storage-volumes.md#storageclass-requirements).

</Prerequisite>
<Prerequisite title="An OCI registry you can push to">

rc captures the system part into an image there, for example `registry.example.com/envs/<name>`. You need a user name and token with push access.

</Prerequisite>
<Prerequisite title="Build Pods can reach the package sources">

A build downloads what the <RcEnvSpec /> names, such as conda-forge packages or tool releases, from inside the cluster.

</Prerequisite>
</Prerequisites>

## Steps {#steps}

1. Create a push <KubernetesSecret /> and the <RcHomeEnvironment />, then point
   `spec.distribution.image` at a repository. `rcctl env create` has no flag
   for it:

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

2. Write the <RcEnvSpec />. `base.image` must be the <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment>'s image, because
   the capture adds its layer on top of it:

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

3. Build it. The build captures `system` into an image first, then runs
   `userSpace` on the home volume:

   ```sh
   rcctl -n development env build devbox --file devbox.envspec.yaml --wait
   rcctl -n development env get devbox     # the revision lists its image
   ```

4. Create a <RcWorkspace /> from it and check:

   ```sh
   rcctl -n development workspace create mine --env devbox
   rcctl -n development exec mine -- sh -c 'jq --version && rg --version && ls -a ~/.dotfiles'
   ```

The Workspace runs the captured image and starts from a <KubernetesCSIVolumeClone>clone</KubernetesCSIVolumeClone> of the
Environment's home. A private dotfiles repository needs a credential: read it
in the setup step from a secret value (see [Values](../../../reference/envspec.md#values)).

## Next steps {#next-steps}

- [Examples](README.md): the other examples.
- [Attach environments to a Workspace](../use.md#attach-environments-to-a-workspace): how Workspaces use Environments.
- [EnvSpec reference](../../../reference/envspec.md): every field of the file.
