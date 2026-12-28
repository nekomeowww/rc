# 示例 {#examples}

每个示例都是完整的：创建<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>、构建、挂接，并检查结果。选一个最接近你需求的示例：

<Cards min="15rem">

<Card icon="i-devicon-nodejs i-devicon-python" title="Node.js 和 Python" link="nodejs-and-python.md">

一个 Workspace 中的两个 Prefix 环境，用 `enva` 切换。

</Card>

<Card icon="i-devicon-go" title="Go 工具链" link="go-toolchain.md">

用 proto 固定 Go 版本，再用 mise 安装代码检查工具。

</Card>

<Card icon="i-devicon-debian" title="系统软件包和 dotfiles" link="system-packages-and-dotfiles.md">

把 apt 软件包捕获到镜像中，把 dotfiles 放进 home。

</Card>

<Card icon="i-devicon-docker" title="从 Dev Container 开始" link="devcontainer.md">

把带有 Features 的 `devcontainer.json` 转成 EnvSpec。

</Card>

<Card icon="i-devicon-pytorch" title="CPU 或 GPU 上的 PyTorch" link="pytorch.md">

用 pixi 从 conda-forge 安装 PyTorch，并挂接到 GPU Workspace。

</Card>

<Card icon="i-mingcute-file-zip-line" title="手动填充 Prefix 环境" link="prefix-by-hand.md">

把压缩包解压到 Prefix 环境中，并把它加入 `PATH`。

</Card>

</Cards>


## 下一步 {#next-steps}

- [创建与构建环境](../build.md#create-an-environment)：示例使用的命令。
- [EnvSpec 参考](../../../reference/envspec.md)：示例设置的每个字段。
