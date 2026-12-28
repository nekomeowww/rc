<script setup>
import Step from '../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../.vitepress/components/steps/Steps.vue'
</script>

# 贡献指南

本页简要介绍一次改动如何进入 rc。完整规则见 [`CONTRIBUTING.md`](../../../../CONTRIBUTING.md) 和 [`AGENTS.md`](../../../../AGENTS.md)。提交第一个 Pull Request 之前请先读一遍。

## 从克隆到 Pull Request {#from-clone-to-pull-request}

<Steps>

<Step title="克隆并构建" icon="i-lucide-git-fork">

```sh
git clone https://github.com/nekomeowww/rc.git
cd rc
make build
```

`make build` 会重新生成 manifest 和 Go 代码，运行 `go fmt` 与 `go vet`，并在 `bin/` 下构建 `manager`、`rcctl` 和 `rc-kube`。

</Step>

<Step title="先给改动分类" icon="i-lucide-list-checks">

动手之前，先说明改动属于哪一类：bug 修复、仅测试、仅文档、小范围重构，或已批准的功能。都不符合时，请拆成更小的切片。见[范围纪律](#scope-discipline)。

</Step>

<Step title="在分支上工作" icon="i-lucide-git-branch">

在主题分支上改动，不要直接改 `main`。一次只聚焦一个行为。提交信息遵循带 scope 的 [Conventional Commits](https://www.conventionalcommits.org/)，例如 `fix(workspaces): ...` 或 `refactor(devices): ...`。[release-please](https://github.com/googleapis/release-please) 会读取这些信息来生成 `CHANGELOG.md` 并决定下一个版本号。

</Step>

<Step title="重新生成你动过的部分" icon="i-lucide-wand-sparkles">

修改 API 类型或 Kubebuilder marker 后运行：

```sh
make manifests
make generate
```

`make generate` 还会重新生成标签与注解注册表、类型化配置解析器，以及文档的参考页。

</Step>

<Step title="修复、测试与 lint" icon="i-lucide-flask-conical">

```sh
make lint-fix
make lint
make test
make test-integration
```

改动控制器、RBAC、部署或集群集成时，还要运行 `make test-e2e`。见[端到端测试](testing/e2e.md)。

</Step>

<Step title="提交 Pull Request" icon="i-lucide-git-pull-request">

说明用户可见的行为，添加或更新测试；当命令、API、生命周期规则或运维要求变化时，更新 README、示例、设计文档或 ADR。测试日志放在 Pull Request 里，不要写进文档。

</Step>

</Steps>

> [!TIP]
> 报告与存储相关的测试结果时，请写明 Kubernetes 版本、CSI 驱动、StorageClass、访问模式，以及是否实际测试了 PVC 克隆。

## 不能手改的文件 {#files-you-must-not-edit}

这些文件是生成的。请修改它们的来源并运行生成器。

| 文件 | 生成方式 |
| --- | --- |
| `config/crd/bases/*.yaml` | `make manifests` |
| `config/rbac/role.yaml` | `make manifests` |
| `config/webhook/manifests.yaml` | `make manifests` |
| `**/zz_generated.*.go` | `make generate` |
| `PROJECT` | `kubebuilder` |

另外两条 Kubebuilder 规则：

- 不要删除 `// +kubebuilder:scaffold:*` 注释。CLI 会在这些 marker 处注入代码。
- 用 `kubebuilder create api` 和 `kubebuilder create webhook` 生成脚手架，不要手动创建这些文件。

RBAC 来自控制器上的 `+kubebuilder:rbac` marker。添加 marker 后运行 `make manifests`，不要手改 `config/rbac/role.yaml`。

## 代码风格要点 {#code-style-essentials}

`make lint-fix` 负责格式化。下面这些规则不会自动处理：

<Cards min="16rem">

<Card icon="i-lucide-rows-3" title="换行后一行一个元素">

map、slice 或 struct 字面量换行时，每个元素或字段单独占一行。

</Card>

<Card icon="i-lucide-folder-code" title="控制器包布局">

`controller.go`、`pass.go`、`watches.go`、`metrics.go`、`finalizer.go`、`doc.go`；其他文件命名为 `${mechanism}_${part}.go`。

</Card>

<Card icon="i-lucide-function-square" title="名词是取值器，其余用动词">

`Name()` 不会失败。会计算、校验或做 I/O 的函数要用动作命名，如 `ComputeBuildKey`。

</Card>

<Card icon="i-lucide-settings-2" title="Option 只是数据">

构造函数叫 `New`、`NewX` 或 `NewXFromY`，可选配置用 `opts ...Option`。Option 只记录一个值。

</Card>

<Card icon="i-lucide-message-square-text" title="Kubernetes 日志风格">

首字母大写、末尾不加句号、用过去时、写出对象类型：`"Created Deployment"`。

</Card>

<Card icon="i-lucide-link" title="来源出处">

每个硬编码的外部值都带有固定版本的 `Source:` 永久链接和 `Reference:` 链接。

</Card>

</Cards>

```go
// Avoid: several entries per line, wrapped.
var failedReasons = map[string]struct{}{
	"SyncFailed": {}, "BootstrapFailed": {},
	"CredentialNotFound": {},
}

// Prefer: one entry per line once the literal wraps.
var failedReasons = map[string]struct{}{
	"SyncFailed":         {},
	"BootstrapFailed":    {},
	"CredentialNotFound": {},
}
```

完整清单见 [`AGENTS.md`](../../../../AGENTS.md) 中的 "Go API Design" 和 "Naming & Comments"：集合变换用 `lo`，只判断成员关系的 map 用 `set.Set`，空 map 和 slice 用 `make`，单纯转换用 `strconv` 而不是 `fmt`，不要对只有本包构造函数才能产生的值做 nil 检查。

## 范围纪律 {#scope-discipline}

- 除非负责人点名，否则不要实现 TODO、路线图或后续阶段的设计。
- 不要把大范围扫描仓库的发现变成顺手修改。
- 不要把无关的清理混进行为改动里，把它记为后续事项。
- 任务中途冒出好点子时，把它记为候选的下一个切片，先完成当前切片。

负责人批准指的是：负责人点名了某个函数、模块或行为，接受了具体方案，或要求做某个具体的下一个切片。TODO 标记或提到未来功能的文档都不算批准。

## 代码标记 {#code-markers}

当你决定*不*做读者可能期待的事情时，留下标记。延期标记要写清缺口、延期原因，以及什么条件下再做。

| 标记 | 用途 |
| --- | --- |
| `TODO:` | 有意留到以后的后续工作 |
| `REVIEW:` | 需要其他维护者或一次设计评审的问题 |
| `NOTICE:` | 魔数、平台怪癖、安全边界、重要的外部背景 |
| `WORKAROUND:` | 只因别处有问题才存在的代码，并写明如何移除 |

```go
// WORKAROUND: why this code is needed.
// Root cause: what actually goes wrong, and where.
// Reference: `file`, command, issue, or pinned URL that shows it.
// Remove when: the condition that makes this code unnecessary.
```

在控制器中，每个 `RequeueAt` 调用和每次非缓存读取都需要各自的 `NOTICE:`。见 [reconcilex](tools/reconcilex.md)。

## 隐私数据 {#private-data}

本仓库是公开的。不要把隐私数据写进代码、测试、fixture、文档、注释、提交信息或 Pull Request 文本。隐私数据指任何关于真实的人、设备、部署或网络的信息：集群、节点和命名空间名称、SSH 主机别名、主机名、私有域名和 IP、云账号 ID、本地路径、用户名、邮箱、token 以及内部任务 ID。

请改用保留的占位值：

| 类型 | 占位值 |
| --- | --- |
| 域名 | `example.com`、`registry.example.com` |
| 邮箱 | `user@example.com` |
| 地址 | `192.0.2.0/24`、`198.51.100.0/24` |
| home 目录 | `/home/user`、`/Users/user` |
| Kind 集群 | `rc-dev`、`kind-rc-dev` |
| 机器 | 只写角色和硬件，例如“一台 Linux GPU 节点” |

推送前检查 diff 和提交信息。如果隐私数据已经上了 GitHub，请停下来告诉维护者；未经批准不要改写已推送的历史。`safety/no-private-data` 这条 [alint](tools/alint.md) 规则会在代码、测试、文档和 manifest 中检查这类数据。

文档也不写验证日志。只在某个环境测得的数量或耗时遵循[性能结论的规则](testing/benchmarks.md#rules-for-performance-claims)。

## 面向编码 Agent 的技能 {#skills-for-coding-agents}

用于修改本仓库的 Agent 技能放在 `.agents/skills/`（`.claude/skills` 链接到这里）：

- `create-pr` 准备 Pull Request，并披露调用方可见的变化：Go API、CRD 字段、CLI 命令和线上格式。
- `use-testify` 介绍如何用 testify 编写 Go 测试。
- `use-buf` 和 `use-buf-plugins` 覆盖 `apis/proto/` 与 `buf*.yaml` 文件。
- `alint-style-miner` 把评审意见整理成 [alint](tools/alint.md) 规则。
