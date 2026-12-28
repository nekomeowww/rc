# Write an EnvSpec {#write-an-envspec}

When you want a setup you can review in pull requests and rebuild from scratch,
define it in an <RcEnvSpec />. Below, you will assemble a <RcHomeEnvironment />
named `dev` piece by piece—<TechNodejs />, <TechGo />, a <TechGit /> config,
and shell aliases—then build it and open a shell in a <RcWorkspace /> running
it.

If you are packaging a standalone toolchain to share across many Workspaces, use
a <RcPrefixEnvironment /> instead. See
[Add a toolchain with an overlay](#add-a-toolchain-with-an-overlay).

## Prerequisites {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl get storageclass">
<Prerequisite title="rcctl reaches the namespace" command="rcctl -n <namespace> env list">

`rcctl` is installed and your kubeconfig points at the cluster. See [Command Line Interface](../cli/README.md#install).

</Prerequisite>
<Prerequisite title="A StorageClass that can clone volumes" command="kubectl get storageclass">

A <KubernetesCSI>CSI driver</KubernetesCSI> must provision it. Pass it with `--storage-class`, or make it the default. See [StorageClass requirements](../operate/storage-volumes.md#storageclass-requirements).

</Prerequisite>
<Prerequisite title="Build Pods can reach the download sources">

A build downloads the tools the EnvSpec names from inside the cluster.

</Prerequisite>
</Prerequisites>

The examples below use the <KubernetesNamespace>namespace</KubernetesNamespace>
`development` and the <KubernetesStorageClass /> `csi-hostpath-sc`; substitute
your own.

## The parts of an EnvSpec {#the-parts-of-an-envspec}

An EnvSpec is a YAML file split into a few top-level sections, each answering a
different question:

| Section | Answers | Runs |
| --- | --- | --- |
| `schemaVersion`, `platform`, `base` | Which schema, which CPU, which image | Read by every build |
| `userSpace` | What to set up in the home: tools, files, and shell steps | In a build, as the Workspace user |
| `overlays` | Which toolchains to install in their own directory | In a build of a Prefix environment |
| `runtime` | What a shell gets when the environment is active | In every shell, through activation |
| `system` | Which packages to add to the root filesystem | Only when the build captures an image |

Builds execute in a fixed order: `userSpace.files`, then `userSpace.tools`,
then `userSpace.setup`, and finally `overlays`. See the
[EnvSpec reference](../../reference/envspec.md) for every available field.

## Step 1: Start with the required fields {#step-1-start-with-the-required-fields}

Create `dev.envspec.yaml` with the three header fields every EnvSpec requires:

```yaml
# dev.envspec.yaml
schemaVersion: envspec/v1
platform:
  arch: amd64
base:
  image: ghcr.io/nekomeowww/rc/runner:<version>
```

- `platform.arch` accepts `amd64` or `arm64`.
- `base.image` should match the <RcRunnerImage>runner image</RcRunnerImage> you
  pass to `--image`. A normal volume build runs in the environment's own image
  and ignores `base`, while an
  [image capture](build.md#add-system-packages) builds directly on top of it.

## Step 2: Install tools {#step-2-install-tools}

Add languages and CLIs under `userSpace.tools`—builds install them with `mise`
and expose them on `PATH` automatically:

```yaml
userSpace:
  tools:
    node: "22"
    go: "1.23"
```

- Versions can be exact (`1.23.4`) or a prefix (`22`) resolved to the newest
  match at build time.
- In a Home environment, tools install into `~/.local/share/mise`. You do not
  need to edit `PATH`: `rc` reads it from `mise env` when recording the <RcEnvironmentRevision>revision</RcEnvironmentRevision>.

## Step 3: Write files {#step-3-write-files}

Declare configuration files to write into home under `userSpace.files`:

```yaml
userSpace:
  tools:
    node: "22"
    go: "1.23"
  files:
    - path: ~/.gitconfig
      content: |
        [init]
          defaultBranch = main
        [pull]
          rebase = true
      mode: "0644"
```

- `path` must start with `~/` (home) or `/workspace/`.
- `mode` is an octal string defaulting to `"0644"` (use `"0600"` for private
  files).
- Existing files are left untouched unless you set `overwrite: true`.

## Step 4: Run setup steps {#step-4-run-setup-steps}

For anything beyond tool lists and static files, add ordered shell steps under
`userSpace.setup`. They run as the Workspace user after `tools` are installed,
so they can call `npm`, `go`, and other freshly installed binaries directly:

```yaml
userSpace:
  # tools and files as above
  setup:
    - name: global-npm-tools
      run: npm install --global pnpm@9
      timeout: 5m
    - name: go-tools
      run: go install golang.org/x/tools/gopls@latest
```

- `name` labels the step in build status and logs, and `timeout` caps how long
  it may run (for example `10m`).
- A build stops at the first failing step: `rcctl env build --wait` reports its
  name, and `rcctl env logs dev` prints its output.

## Step 5: Set what shells get {#step-5-set-what-shells-get}

The `runtime` block defines the environment's <RcActivation>activation</RcActivation>—what
every shell receives when the environment is active—and does not run during the
build:

```yaml
runtime:
  env:
    EDITOR:
      type: literal
      value: vim
  pathPrepend:
    - /home/agent/go/bin
  shellHook: |
    alias gs='git status'
```

- `pathPrepend` uses literal paths rather than `~`, so write the full path
  (`/home/agent` is the home directory in the official runner image, where
  `go install` writes to `~/go/bin`).
- `shellHook` runs in every new interactive shell, making it the right place for
  aliases. Non-shell commands such as `rcctl exec dev -- go version` skip it.

## The complete file {#the-complete-file}

```yaml
# dev.envspec.yaml
schemaVersion: envspec/v1
platform:
  arch: amd64
base:
  image: ghcr.io/nekomeowww/rc/runner:<version>
userSpace:
  tools:
    node: "22"
    go: "1.23"
  files:
    - path: ~/.gitconfig
      content: |
        [init]
          defaultBranch = main
        [pull]
          rebase = true
      mode: "0644"
  setup:
    - name: global-npm-tools
      run: npm install --global pnpm@9
      timeout: 5m
    - name: go-tools
      run: go install golang.org/x/tools/gopls@latest
runtime:
  env:
    EDITOR:
      type: literal
      value: vim
  pathPrepend:
    - /home/agent/go/bin
  shellHook: |
    alias gs='git status'
```

## Step 6: Build it and use it {#step-6-build-it-and-use-it}

1. Create the environment (`Home` is the default scope):

   ```sh
   rcctl -n development env create dev \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc
   ```

2. Build from the file and wait for completion:

   ```sh
   rcctl -n development env build dev --file dev.envspec.yaml --wait
   ```

   Steps stream as they finish, ending with a line like `Built revision 2 of dev`.
   Inspect what was recorded with `rcctl env show dev` (the EnvSpec) and
   `rcctl env get dev` (the computed activation).

3. Spin up a Workspace from it and verify:

   ```sh
   rcctl -n development workspace create mine --env dev
   rcctl -n development exec mine -- node --version
   rcctl -n development exec -it mine -- bash
   ```

   Inside the shell, `gs` and `$EDITOR` come from activation, and `~/.gitconfig`
   is already in place.

## Change it {#change-it}

Edit `dev.envspec.yaml` and re-run `rcctl env build dev --file dev.envspec.yaml --wait`.
Each build creates a new <RcEnvironmentRevision>revision</RcEnvironmentRevision>
that new Workspaces pick up automatically, while existing Workspaces remain on
the revision they pinned until you move them (see
[Update an environment](use.md#update-an-environment)).

Because every build starts from blank storage, the EnvSpec must capture
everything you want to keep—manual tweaks made inside a Workspace are not
carried forward. To turn hand-made changes into EnvSpec lines, use
[Interactive Setup](capture.md).

## Use a secret in a setup step {#use-a-secret-in-a-setup-step}

Setup steps can read credentials—such as a token for a private package registry—without
baking them into the revision. Declare the <KubernetesSecret /> on the <RcWorkspaceEnvironment />
under `spec.buildSecretRefs`, then reference its `id` with `type: secret`:

```yaml
# In the WorkspaceEnvironment
spec:
  buildSecretRefs:
    - id: npm-token
      secretName: npm
      key: token
```

```yaml
# In the EnvSpec
userSpace:
  setup:
    - name: npm-login
      run: npm config set //npm.example.com/:_authToken "$NPM_TOKEN"
      env:
        NPM_TOKEN:
          type: secret
          value: npm-token
```

The secret is injected only while that step runs. You cannot use `type: secret`
in `runtime.env`, because activation is stored in plain text with the revision.
See [Values](../../reference/envspec.md#values).

## Add a toolchain with an overlay {#add-a-toolchain-with-an-overlay}

An overlay installs a self-contained toolchain into its own directory under
`/opt/rc/envs/<env>` and wires its `bin` directory into activation. Overlays
require a <RcPrefixEnvironment />—a Home environment rejects them with
`OverlaysNeedPrefix`. Supported kinds are `pixi` (conda packages), `proto`, and
`mise`:

```yaml
# node.envspec.yaml, for: rcctl env create node --scope Prefix
schemaVersion: envspec/v1
platform:
  arch: amd64
base:
  image: ghcr.io/nekomeowww/rc/runner:<version>
overlays:
  - name: node
    kind: proto
    files:
      .prototools: |
        node = "22.12.0"
```

A Workspace can mount any number of Prefix environments alongside its single
Home environment, switching between them per shell with <RcEnva />
(`enva shell <name>`). See
[Build an environment from an EnvSpec](build.md#build-an-environment-from-an-envspec)
for a pixi walkthrough, and
[Home and Prefix environments](README.md#home-and-prefix-environments) for how
the two scopes compare.

## Next steps {#next-steps}

- [EnvSpec reference](../../reference/envspec.md): every field, and which ones a build, a capture, and a commit use.
- [Add system packages](build.md#add-system-packages): the `system` section, which needs an image capture.
- [Examples](examples/README.md): complete environments for Node.js and Python, Go, dotfiles, Dev Containers, and PyTorch.
