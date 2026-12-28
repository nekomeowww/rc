# 示例 {#examples}

这里整理了常见工具链配置的端到端示例。每篇都会完整走通创建<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>、构建或捕获 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>、挂接到 <RcWorkspace /> 并验证结果的全流程。按你的技术栈选择最接近的方案：

<Cards min="15rem">

<Card icon="i-devicon-nodejs i-devicon-python" title="Node.js 和 Python" link="nodejs-and-python.md">

在同一个 Workspace 中挂载两个 Prefix 环境，并用 `enva` 随时切换。

</Card>

<Card icon="i-devicon-go" title="Go 工具链" link="go-toolchain.md">

用 proto 固定 Go 版本，配合 mise 统一安装代码检查工具。

</Card>

<Card icon="i-devicon-debian" title="系统软件包和 dotfiles" link="system-packages-and-dotfiles.md">

将 apt 软件包捕获到镜像层，同时把 dotfiles 预置进 home 卷。

</Card>

<Card icon="i-devicon-docker" title="从 Dev Container 开始" link="devcontainer.md">

把带 Features 的 `devcontainer.json` 手动转换为 EnvSpec。

</Card>

<Card icon="i-devicon-pytorch" title="CPU 或 GPU 上的 PyTorch" link="pytorch.md">

用 pixi 从 conda-forge 安装 PyTorch，支持纯 CPU 与 NVIDIA GPU 两种 Workspace。

</Card>

<Card icon="i-mingcute-file-zip-line" title="手动填充 Prefix 环境" link="prefix-by-hand.md">

直接解压压缩包到 Prefix 目录，并手动把它的 `bin` 目录加入 `PATH`。

</Card>

</Cards>

## 下一步 {#next-steps}

- [创建与构建环境](../build.md#create-an-environment)：上述示例用到的 `rcctl env` 命令详解。
- [EnvSpec 参考](../../../reference/envspec.md)：所有配置字段的完整说明。
