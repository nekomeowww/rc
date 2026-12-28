# Examples {#examples}

Each example is complete: create the <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment>, build it, attach it, and
check the result. Pick the one closest to what you need:

<Cards min="15rem">

<Card icon="i-devicon-nodejs i-devicon-python" title="Node.js and Python" link="nodejs-and-python.md">

Two Prefix environments in one Workspace, switched with `enva`.

</Card>

<Card icon="i-devicon-go" title="Go toolchain" link="go-toolchain.md">

A pinned Go release from proto, plus linters from mise.

</Card>

<Card icon="i-devicon-debian" title="System packages and dotfiles" link="system-packages-and-dotfiles.md">

apt packages captured into an image, and your dotfiles in the home.

</Card>

<Card icon="i-devicon-docker" title="From a Dev Container" link="devcontainer.md">

Turn a `devcontainer.json` with Features into an EnvSpec.

</Card>

<Card icon="i-devicon-pytorch" title="PyTorch on CPU or GPU" link="pytorch.md">

PyTorch from conda-forge with pixi, attached to a GPU Workspace.

</Card>

<Card icon="i-mingcute-file-zip-line" title="Fill a Prefix by hand" link="prefix-by-hand.md">

Unpack a tarball into a Prefix environment and add its `PATH`.

</Card>

</Cards>


## Next steps {#next-steps}

- [Create and build environments](../build.md#create-an-environment): the commands the examples use.
- [EnvSpec reference](../../../reference/envspec.md): every field the examples set.
