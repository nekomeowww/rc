# Set up a Workspace from a Dev Container {#example-devcontainer}

Bring an existing repository's `.devcontainer/devcontainer.json`—base image, <TechDevContainer>Dev Container Features</TechDevContainer>, `remoteEnv`, and `postCreateCommand`—into `rc` as a reusable <RcHomeEnvironment />. Because Features install as `root` into the root filesystem just like system packages, `rc` captures them into an OCI image and needs a writable registry (see [System packages and dotfiles](system-packages-and-dotfiles.md)).

> [!NOTE]
> `rcctl env build` only accepts an <RcEnvSpec /> today—it does not read `devcontainer.json` directly. The <RcEnva /> library includes a converter (`envspec.NewFromDevcontainer` in [`enva/pkg/envspec`](../../../../../../enva/pkg/envspec/devcontainer.go)), though neither `rcctl` nor `rc-kube` invokes it yet. Use the mapping table in step 2, which matches the converter's exact rules.

## Prerequisites {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass
kubectl -n <namespace> get secret registry-push -o jsonpath='{.type}'">
<Prerequisite title="rcctl reaches the namespace" command="rcctl -n <namespace> env list">

Ensure <Rcctl /> is installed and your kubeconfig points at the target cluster. See [Command Line Interface](../../cli/README.md#install).

</Prerequisite>
<Prerequisite title="A StorageClass that can clone volumes" command="kubectl get storageclass">

Use a <KubernetesStorageClass /> backed by a <KubernetesCSI>CSI driver</KubernetesCSI> that supports <KubernetesCSIVolumeClone>volume cloning</KubernetesCSIVolumeClone> (pass it via `--storage-class` or set it as default; Kind's `standard` class cannot clone). See [StorageClass requirements](../../operate/storage-volumes.md#storageclass-requirements).

</Prerequisite>
<Prerequisite title="An OCI registry you can push to">

Captured system layers are pushed as images (for example `registry.example.com/envs/<name>`), so you need credentials with push access.

</Prerequisite>
<Prerequisite title="A push Secret for the registry" command="kubectl -n <namespace> get secret registry-push -o jsonpath='{.type}'">

Expect `kubernetes.io/dockerconfigjson`. Create it following [System packages and dotfiles](system-packages-and-dotfiles.md).

</Prerequisite>
<Prerequisite title="Build Pods can reach the package sources">

Each <RcEnvironmentBuild>environment build</RcEnvironmentBuild> downloads declared Features and packages from inside the cluster.

</Prerequisite>
</Prerequisites>

## Steps {#steps}

1. Start from the project's `devcontainer.json`:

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

2. Translate each supported key into an <RcEnvSpec />:

   | `devcontainer.json` | EnvSpec | Notes |
   | --- | --- | --- |
   | `image` | `base.image`, and `--image` of the <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> | Both must name the same image, because the capture adds its layer on top of the image the build <KubernetesPod /> runs. |
   | `features` | `system.layers[].feature` (`ref`, `with`) | One layer per Feature. A string value, such as `"22"`, is short for `{"version": "22"}`. Options are strings, booleans, or integers. |
   | `remoteEnv` | `runtime.env`, each with `type: literal` | Omit variables with an empty value. |
   | `postCreateCommand` | `userSpace.setup` | A string becomes one step; an array becomes one quoted command line; an object becomes one named step per key. |
   | `workspaceFolder` | omit | Maps to `runtime.workdir`, which builds reject with `UnsupportedRuntime`. |
   | `build.dockerfile`, `dockerFile`, `dockerComposeFile` | not supported | EnvSpec builds on a prebuilt image. Build and push the image first, then reference it in `image`. |
   | Everything else (`forwardPorts`, `customizations`, `mounts`, `runArgs`, `containerEnv`, `remoteUser`, `onCreateCommand`, `postStartCommand`, etc.) | omit | Ignored by the converter and rejected as unknown fields by EnvSpec validation. |

   The translated spec:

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

3. Create the <RcHomeEnvironment /> using the same `--image`, and patch `spec.distribution.image` with the push <KubernetesSecret /> created in [System packages and dotfiles](system-packages-and-dotfiles.md):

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

4. Build the environment. The capture pulls each Feature, runs its `install.sh` as `root`, pushes the resulting image, and then executes `userSpace.setup` in the home volume:

   ```sh
   rcctl -n development env build webapp --file webapp.envspec.yaml --wait
   rcctl -n development env get webapp     # the revision lists its image
   ```

5. Create a <RcWorkspace /> from `webapp` and verify the installed CLI, Git config, and environment variable:

   ```sh
   rcctl -n development workspace create web --env webapp
   rcctl -n development exec web -- gh --version
   rcctl -n development exec web -- git config --global init.defaultBranch   # main
   rcctl -n development exec web -- sh -c 'echo "$EDITOR"'                    # vim
   ```

How `rc` executes Features:

- **Order:** Features install after `system.packages`, sorted by `installsAfter` and `dependsOn` metadata (and otherwise in `system.layers` order). Dependencies listed in `dependsOn` are not fetched automatically—declare them explicitly in `system.layers`.
- **Users:** Install scripts run with `agent` (home `/home/agent`) as both remote user and container user, matching the `rc` <RcRunnerImage>runner image</RcRunnerImage>.
- **Variables:** A Feature's `containerEnv` propagates to subsequent steps and into the captured image.
- **Disallowed options:** Features requesting `privileged`, `capAdd`, `securityOpt`, `mounts`, or `entrypoint` fail the build with `dev container feature "ID" is disallowed: forbidden fields [...]` (inspect via `rcctl env build --wait` or `rcctl env logs`). For <TechDocker /> inside a Workspace, enable rc's [Docker feature](../../deploy/features/docker.md) instead of a Docker-in-Docker Feature.

Key differences from a standard <TechDevContainer />:

- `userSpace.setup` runs once at build time against the home volume, without a repository checkout. Repo-dependent steps (such as `npm install`) belong inside the Workspace, not the EnvSpec.
- Custom base images in `image` must satisfy the [requirements of a custom Linux image](../../operate/README.md#build-a-custom-linux-image) and include an `agent` user for Features that expect a remote user.
- Features require a <TechLinux /> Home environment with `spec.distribution.image`; a <RcPrefixEnvironment /> never applies the `system` section.

## Next steps {#next-steps}

- [Examples](README.md): the other environment recipes.
- [Attach environments to a Workspace](../use.md#attach-environments-to-a-workspace): how Workspaces mount and activate Environments.
- [EnvSpec reference](../../../reference/envspec.md): full schema for every field.
