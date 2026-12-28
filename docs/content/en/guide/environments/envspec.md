# Write an EnvSpec {#write-an-envspec}

This tutorial writes an <RcEnvSpec /> one section at a time. You start with the
three fields every EnvSpec needs, then add tools, files, setup steps, and the
variables shells get. At the end you build it and open a shell in
a <RcWorkspace /> that uses it.

The example is a <RcHomeEnvironment /> named `dev` for your own shell: Node.js
and Go, a Git configuration, and an alias. For a toolchain that many
Workspaces share, use a <RcPrefixEnvironment /> instead. See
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

The examples use the namespace `development` and the StorageClass
`csi-hostpath-sc`. Replace them with your own.

## The parts of an EnvSpec {#the-parts-of-an-envspec}

An EnvSpec is a YAML file with a few top-level sections. Each one answers a
different question:

| Section | Answers | Runs |
| --- | --- | --- |
| `schemaVersion`, `platform`, `base` | Which schema, which CPU, which image | Read by every build |
| `userSpace` | What to set up in the home: tools, files, and shell steps | In a build, as the Workspace user |
| `overlays` | Which toolchains to install in their own directory | In a build of a Prefix environment |
| `runtime` | What a shell gets when the environment is active | In every shell, through activation |
| `system` | Which packages to add to the root filesystem | Only when the build captures an image |

A build runs `userSpace` in a fixed order: `files`, then `tools`, then `setup`,
then the overlays. The [EnvSpec reference](../../reference/envspec.md) lists every field.

## Step 1: Start with the required fields {#step-1-start-with-the-required-fields}

Create `dev.envspec.yaml` with the three fields that every EnvSpec needs:

```yaml
# dev.envspec.yaml
schemaVersion: envspec/v1
platform:
  arch: amd64
base:
  image: ghcr.io/nekomeowww/rc/runner:<version>
```

- `schemaVersion` is always `envspec/v1`.
- `platform.arch` is the CPU architecture: `amd64` or `arm64`.
- `base.image` is the image the environment starts from. Use the same runner
  image that you give the environment with `--image`. A build runs in the
  environment's image and ignores `base`, but an
  [image capture](build.md#add-system-packages) builds on top of it.

Nothing is installed yet. The next steps add what the environment holds.

## Step 2: Install tools {#step-2-install-tools}

List tools and versions under `userSpace.tools`. A build installs them with
`mise`, and every shell gets them on `PATH`:

```yaml
userSpace:
  tools:
    node: "22"
    go: "1.23"
```

A version can be exact (`1.23.4`) or a prefix (`22`) that `mise` resolves to
the newest match at build time. In a Home environment, the tools install into
`~/.local/share/mise`. You do not set `PATH` yourself: rc reads it from
`mise env` when it makes the revision.

## Step 3: Write files {#step-3-write-files}

Add files to write into the home under `userSpace.files`:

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

- `path` must start with `~/` (the home) or `/workspace/`.
- `mode` is an octal string. The default is `"0644"`; use `"0600"` for a file
  only you should read.
- An existing file is kept unless you add `overwrite: true`.

## Step 4: Run setup steps {#step-4-run-setup-steps}

For anything that a file or a tool list cannot express, add shell steps under
`userSpace.setup`. They run in order, as the Workspace user, after the tools
are installed, so the steps can use them:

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

- `name` labels the step in build status and logs.
- `timeout` stops a step that runs too long, such as `10m`.
- A build stops at the first step that fails. `rcctl env build --wait` names
  it, and `rcctl env logs dev` shows its output.

## Step 5: Set what shells get {#step-5-set-what-shells-get}

The `runtime` section is the environment's <RcActivation>activation</RcActivation>: what every shell gets
when the environment is active. It does not run during the build.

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

- `env` sets variables. Each value is `type: literal` with a `value`.
- `pathPrepend` puts directories in front of `PATH`. Paths are used as
  written, so write the full path: `/home/agent` is the home in the rc runner
  image, and `go install` writes to `~/go/bin`.
- `shellHook` is shell source that each new shell runs, such as aliases.
  Processes started without a shell, such as `rcctl exec dev -- go version`,
  do not run it.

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

1. Create the environment. A Home environment is the default scope:

   ```sh
   rcctl -n development env create dev \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc
   ```

2. Build it from the file and wait:

   ```sh
   rcctl -n development env build dev --file dev.envspec.yaml --wait
   ```

   The command prints each step as it finishes and ends with a line such as
   `Built revision 2 of dev`. `rcctl env show dev` prints the EnvSpec that the
   revision stores, and `rcctl env get dev` shows its activation.

3. Create a Workspace from it and check the result:

   ```sh
   rcctl -n development workspace create mine --env dev
   rcctl -n development exec mine -- node --version
   rcctl -n development exec -it mine -- bash
   ```

   In the shell, `gs` and `$EDITOR` come from the activation, and
   `~/.gitconfig` is in the home.

## Change it {#change-it}

Edit `dev.envspec.yaml` and run `rcctl env build dev --file dev.envspec.yaml --wait`
again. Each build makes a new <RcEnvironmentRevision>revision</RcEnvironmentRevision>. New Workspaces get it, and
existing Workspaces keep the revision they pinned until you move them. See
[Update an environment](use.md#update-an-environment).

A build starts from blank storage, so the EnvSpec must describe everything.
A change you made by hand in a Workspace is not carried over. To turn such a
change into EnvSpec lines, use [Interactive Setup](capture.md).

## Use a secret in a setup step {#use-a-secret-in-a-setup-step}

A setup step can read a secret, such as a token for a private package index,
without storing it in the revision. Name the Kubernetes Secret in the
environment's `spec.buildSecretRefs`, then refer to it by `id` with
`type: secret`:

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

The value is read only while the step runs. `runtime.env` cannot use a secret,
because activation is stored with the revision. See [Values](../../reference/envspec.md#values).

## Add a toolchain with an overlay {#add-a-toolchain-with-an-overlay}

An overlay installs a toolchain into its own directory under
`/opt/rc/envs/<env>`, and activation puts its `bin` on `PATH`. Overlays need a
Prefix environment; a Home environment rejects them with reason
`OverlaysNeedPrefix`. The kinds are `pixi` (conda packages), `proto`, and `mise`:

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

A Workspace can mount many Prefix environments next to its one Home
environment, and `enva shell <name>` switches between them per shell. See
[Build an environment from an EnvSpec](build.md#build-an-environment-from-an-envspec)
for a pixi example, and [Home and Prefix environments](README.md#home-and-prefix-environments) for the difference.

## Next steps {#next-steps}

- [EnvSpec reference](../../reference/envspec.md): every field, and which ones a build, a capture, and a commit use.
- [Add system packages](build.md#add-system-packages): the `system` section, which needs an image capture.
- [Examples](examples/README.md): complete environments for Node.js and Python, Go, dotfiles, Dev Containers, and PyTorch.
