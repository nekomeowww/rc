# Examples {#examples}

End-to-end recipes for common toolchain setups. Each walkthrough covers creating the <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment>, building or capturing a <RcEnvironmentRevision>revision</RcEnvironmentRevision>, attaching it to a <RcWorkspace />, and verifying the result. Pick the pattern closest to your stack:

<Cards min="15rem">

<Card icon="i-devicon-nodejs i-devicon-python" title="Node.js and Python" link="nodejs-and-python.md">

Mount two Prefix environments in one Workspace and switch between them with `enva`.

</Card>

<Card icon="i-devicon-go" title="Go toolchain" link="go-toolchain.md">

Pin a Go release with proto alongside linters managed by mise.

</Card>

<Card icon="i-devicon-debian" title="System packages and dotfiles" link="system-packages-and-dotfiles.md">

Capture apt packages into a runner image and seed dotfiles in the home volume.

</Card>

<Card icon="i-devicon-docker" title="From a Dev Container" link="devcontainer.md">

Translate a `devcontainer.json` with Features into an EnvSpec.

</Card>

<Card icon="i-devicon-pytorch" title="PyTorch on CPU or GPU" link="pytorch.md">

Install PyTorch from conda-forge with pixi and attach it to a CPU or GPU Workspace.

</Card>

<Card icon="i-mingcute-file-zip-line" title="Fill a Prefix by hand" link="prefix-by-hand.md">

Unpack a tarball into a Prefix environment and register its `PATH` manually.

</Card>

</Cards>

## Next steps {#next-steps}

- [Create and build environments](../build.md#create-an-environment): the `rcctl env` commands used across these recipes.
- [EnvSpec reference](../../../reference/envspec.md): full schema for every field shown here.
