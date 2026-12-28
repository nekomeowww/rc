# Set up a Workspace from a Dev Container {#example-devcontainer}

Goal: reuse a project's `.devcontainer/devcontainer.json`, with its
image, <TechDevContainer>Dev Container Features</TechDevContainer>, variables,
and `postCreateCommand`, as a <RcHomeEnvironment />.

> [!NOTE]
> rc has no command that reads `devcontainer.json` yet. `rcctl env build`
> takes only an <RcEnvSpec />. The <RcEnva /> library has a converter
> (`envspec.NewFromDevcontainer` in
> [`enva/pkg/envspec`](../../../../../../enva/pkg/envspec/devcontainer.go)), but
> `rcctl` and `rc-kube` do not call it. Translate the file by hand with the
> table in step 2. The table follows the converter's rules.

Features install as root into the root filesystem, like system packages. rc
keeps them by capturing an image, so this <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> needs an OCI registry
you can push to, as in
[System packages and dotfiles](system-packages-and-dotfiles.md).

## Prerequisites {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass
kubectl -n <namespace> get secret registry-push -o jsonpath='{.type}'">
<Prerequisite title="rcctl reaches the namespace" command="rcctl -n <namespace> env list">

`rcctl` is installed and your kubeconfig points at the cluster. See [Command Line Interface](../../cli/README.md#install).

</Prerequisite>
<Prerequisite title="A StorageClass that can clone volumes" command="kubectl get storageclass">

A <KubernetesCSI>CSI driver</KubernetesCSI> must provision it. Pass it with `--storage-class`, or make it the default. Kind's `standard` class cannot clone. See [StorageClass requirements](../../operate/storage-volumes.md#storageclass-requirements).

</Prerequisite>
<Prerequisite title="An OCI registry you can push to">

rc captures the system part into an image there, for example `registry.example.com/envs/<name>`. You need a user name and token with push access.

</Prerequisite>
<Prerequisite title="A push Secret for the registry" command="kubectl -n <namespace> get secret registry-push -o jsonpath='{.type}'">

The command prints `kubernetes.io/dockerconfigjson`. Create it as in [System packages and dotfiles](system-packages-and-dotfiles.md).

</Prerequisite>
<Prerequisite title="Build Pods can reach the package sources">

A build downloads what the <RcEnvSpec /> names, such as conda-forge packages or tool releases, from inside the cluster.

</Prerequisite>
</Prerequisites>

## Steps {#steps}

1. Start from the `devcontainer.json`:

   ```jsonc
   // .devcontainer/devcontainer.json
   {
     "name": "webapp",
     "image": "ghcr.io/nekomeowww/rc/runner:<version>",
     "features": {
       "ghcr.io/devcontainers/features/github-cli:1": {
         "installDirectlyFromGitHubRelease": true
       }
     },
     "remoteEnv": {
       "EDITOR": "vim"
     },
     "postCreateCommand": {
       "git-defaults": "git config --global init.defaultBranch main",
       "projects": "mkdir -p ~/projects"
     },
     "workspaceFolder": "/workspace",
     "forwardPorts": [3000],
     "customizations": {
       "vscode": {
         "extensions": ["dbaeumer.vscode-eslint"]
       }
     }
   }
   ```

2. Map each key to the <RcEnvSpec />:

   | `devcontainer.json` | EnvSpec | Notes |
   | --- | --- | --- |
   | `image` | `base.image`, and `--image` of the <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> | Both must name the same image, because the capture adds its layer on top of the image the build <KubernetesPod /> runs. |
   | `features` | `system.layers[].feature` (`ref`, `with`) | One layer per Feature. A string value, such as `"22"`, is short for `{"version": "22"}`. Options are strings, booleans, or integers. |
   | `remoteEnv` | `runtime.env`, each with `type: literal` | Leave out variables with an empty value. |
   | `postCreateCommand` | `userSpace.setup` | A string becomes one step. An array becomes one quoted command line. An object becomes one step per key, named after the key. |
   | `workspaceFolder` | leave it out | It would be `runtime.workdir`, which builds reject with reason `UnsupportedRuntime`. |
   | `build.dockerfile`, `dockerFile`, `dockerComposeFile` | not supported | An EnvSpec builds on an image. It has no Dockerfile or Compose source. Build the image first and name it in `image`. |
   | Anything else, such as `forwardPorts`, `customizations`, `mounts`, `runArgs`, `containerEnv`, `remoteUser`, `onCreateCommand`, or `postStartCommand` | leave it out | The converter ignores these keys. An EnvSpec rejects unknown fields, so do not copy them in. |

   The result:

   ```yaml
   # webapp.envspec.yaml
   schemaVersion: envspec/v1
   platform:
     arch: amd64
   base:
     image: ghcr.io/nekomeowww/rc/runner:<version>
   system:
     layers:
       - name: github-cli
         feature:
           ref: ghcr.io/devcontainers/features/github-cli:1
           with:
             installDirectlyFromGitHubRelease: true
   userSpace:
     setup:
       - name: git-defaults
         run: git config --global init.defaultBranch main
       - name: projects
         run: mkdir -p ~/projects
   runtime:
     env:
       EDITOR:
         type: literal
         value: vim
   ```

3. Create the <RcHomeEnvironment /> with the same image, and point
   `spec.distribution.image` at a repository. The push <KubernetesSecret /> is the one from
   [System packages and dotfiles](system-packages-and-dotfiles.md):

   ```sh
   rcctl -n development env create webapp \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc

   kubectl -n development patch workspaceenvironment webapp --type merge -p '{
     "spec": {"distribution": {"image": {
       "repository": "registry.example.com/envs/webapp",
       "pushSecretRef": {"name": "registry-push"}
     }}}
   }'
   ```

4. Build it. The capture pulls each Feature, runs its `install.sh` as root,
   and pushes the image. Then the setup steps run in the home:

   ```sh
   rcctl -n development env build webapp --file webapp.envspec.yaml --wait
   rcctl -n development env get webapp     # the revision lists its image
   ```

5. Create a <RcWorkspace /> from it and check:

   ```sh
   rcctl -n development workspace create web --env webapp
   rcctl -n development exec web -- gh --version
   rcctl -n development exec web -- git config --global init.defaultBranch   # main
   rcctl -n development exec web -- sh -c 'echo "$EDITOR"'                    # vim
   ```

How rc runs Features:

- **Order.** rc installs Features after `system.packages`. Features are sorted
  by their `installsAfter` and `dependsOn` metadata, and otherwise keep the
  order of `system.layers`. A Feature that `dependsOn` lists is not fetched
  for you. List it in the EnvSpec too.
- **Users.** The install script runs with `agent` (home `/home/agent`) as both
  the remote user and the container user. The rc <RcRunnerImage>runner image</RcRunnerImage> has this user.
- **Variables.** A Feature's `containerEnv` applies to the later steps and to
  the captured image.
- **Rejected Features.** A Feature whose metadata asks for `privileged`,
  `capAdd`, `securityOpt`, `mounts`, or an `entrypoint` fails the build with
  `dev container feature "ID" is disallowed: forbidden fields [...]`. Read
  the message with `rcctl env build --wait` or `rcctl env logs`. For <TechDocker /> in
  a Workspace, use rc's [Docker feature](../../deploy/features/docker.md) instead of
  a Docker-in-Docker Feature.

What differs from a <TechDevContainer />:

- Setup steps run once, at build time, in the home. They do not see your
  repository. Commands that need the checkout, such as `npm install`, belong
  in the Workspace, not in the EnvSpec.
- Another image in `image`, such as a Dev Container base image, works only if
  it meets the
  [requirements of a custom Linux image](../../operate/README.md#build-a-custom-linux-image),
  and Features that use the remote user expect an `agent` user in it.
- Features need a <TechLinux /> Home environment with `spec.distribution.image`.
  A <RcPrefixEnvironment /> never applies the `system` part.

## Next steps {#next-steps}

- [Examples](README.md): the other examples.
- [Attach environments to a Workspace](../use.md#attach-environments-to-a-workspace): how Workspaces use Environments.
- [EnvSpec reference](../../../reference/envspec.md): every field of the file.
