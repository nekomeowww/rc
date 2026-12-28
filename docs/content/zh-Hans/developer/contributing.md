<script setup>
import Step from '../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../.vitepress/components/steps/Steps.vue'
</script>

# 贡献指南

向 rc 提交代码的工作流、编码风格与仓库卫生规范。提交第一个 Pull Request 前，请通读 [`CONTRIBUTING.md`](../../../../CONTRIBUTING.md) 与 [`AGENTS.md`](../../../../AGENTS.md)。

## 从克隆到 Pull Request {#from-clone-to-pull-request}

<Steps>

<Step title="克隆并构建" icon="i-lucide-git-fork">

```sh
git clone https://github.com/nekomeowww/rc.git
cd rc
make build
```

`make build` 重新生成清单与 <TechGo /> 代码，执行 `go fmt` 与 `go vet`，并在 `bin/` 下构建 `manager`、`rcctl` 和 `rc-kube`。

</Step>

<Step title="明确改动类别" icon="i-lucide-list-checks">

动工前先给改动定性：bug 修复、仅测试、仅文档、小范围重构，或已获批准的新功能。若均不符合，先拆出更小的切片（[范围纪律](#scope-discipline)）。

</Step>

<Step title="在独立分支开发" icon="i-lucide-git-branch">

始终在主题分支上改动，不要直接提交到 `main`，每次 PR 聚焦单一行为。

- **提交格式：** 遵循带 scope 的 [Conventional Commits](https://www.conventionalcommits.org/)，如 `fix(workspaces): ...` 或 `refactor(devices): ...`。
- **版本发布：** [release-please](https://github.com/googleapis/release-please) 解析提交记录来维护 `CHANGELOG.md` 并计算下一个版本号。

</Step>

<Step title="重新生成派生文件" icon="i-lucide-wand-sparkles">

修改 API 类型、Kubebuilder marker、元数据 YAML 或配置结构后运行：

```sh
make manifests
make generate
```

`make generate` 同步刷新标签与注解注册表、类型化 `cfval` 解析器以及参考文档页。

</Step>

<Step title="格式化、测试与 lint" icon="i-lucide-flask-conical">

```sh
make lint-fix
make lint
make test
make test-integration
```

涉及控制器、RBAC、部署清单或集群集成的改动，还需运行 `make test-e2e`（[端到端测试](testing/e2e.md)）。

</Step>

<Step title="提交 Pull Request" icon="i-lucide-git-pull-request">

写清用户可见的行为变化，补充或更新测试；若命令、API、生命周期规则或运维要求有变，同步更新 README、示例、设计文档或 ADR。测试日志留在 Pull Request 描述中，不要写进仓库文档。

</Step>

</Steps>

> [!TIP]
> 汇报存储相关测试结果时，请注明 <Kubernetes /> 版本、<KubernetesCSI /> 驱动、<KubernetesStorageClass />、访问模式，以及是否验证了 <KubernetesCSIVolumeClone />。

## 不能手改的文件 {#files-you-must-not-edit}

下表文件均由工具生成，需修改源定义后重新运行对应命令：

| 文件 | 生成方式 |
| --- | --- |
| `config/crd/bases/*.yaml` | `make manifests` |
| `config/rbac/role.yaml` | `make manifests` |
| `config/webhook/manifests.yaml` | `make manifests` |
| `**/zz_generated.*.go` | `make generate` |
| `PROJECT` | `kubebuilder` |

Kubebuilder 约束：

- **保留脚手架标记：** 切勿删除 `// +kubebuilder:scaffold:*` 注释，CLI 依赖这些锚点注入代码。
- **使用 CLI 生成脚手架：** 新增 API 与 webhook 必须通过 `kubebuilder create api` 和 `kubebuilder create webhook` 创建，勿手动建文件。
- **通过 marker 维护 RBAC：** 在控制器上添加 `+kubebuilder:rbac` marker 后运行 `make manifests`，勿手改 `config/rbac/role.yaml`。

## 代码风格要点 {#code-style-essentials}

机械格式交由 `make lint-fix`，下列规则需在编写时主动遵守：

<Cards min="16rem">

<Card icon="i-lucide-rows-3" title="换行后每行一项">

map、slice 或 struct 字面量跨行时，每个元素或字段独占一行。

</Card>

<Card icon="i-lucide-folder-code" title="控制器包布局">

标准文件为 `controller.go`、`pass.go`、`watches.go`、`metrics.go`、`finalizer.go`、`doc.go`；其余按 `${mechanism}_${part}.go` 命名。

</Card>

<Card icon="i-lucide-function-square" title="名词取值，动词执行">

`Name()` 等取值函数不可失败；涉及计算、校验或 I/O 的函数以动作命名，如 `ComputeBuildKey`。

</Card>

<Card icon="i-lucide-settings-2" title="Option 仅承载数据">

构造函数命名为 `New`、`NewX` 或 `NewXFromY` 并接收 `opts ...Option`。Option 只记录值，不执行副作用。

</Card>

<Card icon="i-lucide-message-square-text" title="Kubernetes 日志风格">

首字母大写、不加句号、使用过去时并点明对象类型：`"Created Deployment"`。

</Card>

<Card icon="i-lucide-link" title="外部来源可溯">

硬编码的外部取值须附带固定提交的 `Source:` 永久链接与 `Reference:` 说明链接。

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

完整约定见 [`AGENTS.md`](../../../../AGENTS.md) 中的 "Go API Design" 与 "Naming & Comments"：

- 集合变换优先用 `lo`，纯成员判断的 map 改用 `set.Set`。
- 空 map 与 slice 用 `make` 构造；简单类型转换用 `strconv` 而非 `fmt`。
- 仅由本包构造函数产生的值不做多余的 nil 检查。

## 范围纪律 {#scope-discipline}

- 未经负责人明确指定，不要擅自实现 `TODO`、路线图条目或后续阶段设计。
- 不要在泛扫仓库时顺手夹带无关修改。
- 不要把无关清理混入行为变更，记作后续事项即可。
- 任务中途发现值得改进的点，记为候选下一切片，先把当前切片做完。

所谓“负责人批准”，是指明确点名函数、模块或行为，采纳具体方案，或指派下一切片。代码里的 `TODO:` 或文档中提及的未来规划不算批准。

## 代码标记 {#code-markers}

当有意略过读者可能预期的处理时，留一条明确标记；延期标记须写清缺口、原因及解锁条件：

| 标记 | 用途 |
| --- | --- |
| `TODO:` | 有意延后的后续工作 |
| `REVIEW:` | 需其他维护者复核或设计评审的疑点 |
| `NOTICE:` | 魔数、平台差异、安全边界或关键外部背景 |
| `WORKAROUND:` | 仅因外部缺陷而存在的权宜代码，须注明移除条件 |

```go
// WORKAROUND: why this code is needed.
// Root cause: what actually goes wrong, and where.
// Reference: `file`, command, issue, or pinned URL that shows it.
// Remove when: the condition that makes this code unnecessary.
```

控制器中，每处 `RequeueAt` 与非缓存读取都必须附带 `NOTICE:`，说明为何 watch 或缓存无法覆盖（[reconcilex](tools/reconcilex.md)）。

## 隐私数据 {#private-data}

本仓库完全公开，切勿在代码、测试、fixture、文档、注释、提交信息或 PR 描述中写入隐私数据，包括真实人员、设备、部署与网络信息：集群/节点/命名空间名称、<TechSSH /> 主机别名、主机名、私有域名与 IP、云账号 ID、本机路径、用户名、邮箱、令牌及内部任务 ID。

统一改用保留占位值：

| 类型 | 占位值 |
| --- | --- |
| 域名 | `example.com`、`registry.example.com` |
| 邮箱 | `user@example.com` |
| 地址 | `192.0.2.0/24`、`198.51.100.0/24` |
| home 目录 | `/home/user`、`/Users/user` |
| Kind 集群 | `rc-dev`、`kind-rc-dev` |
| 机器 | 仅描述角色与硬件，如“一台 Linux GPU 节点” |

防泄露要求：

- **推送前自查：** 推送前检查 diff 与提交信息；[alint](tools/alint.md) 的 `safety/no-private-data` 规则覆盖代码、测试、文档与清单。
- **已泄露处置：** 若隐私数据已推送到 GitHub，立即停止操作并通知维护者，未经批准不得改写远端历史。
- **文档与实测数据：** 文档不收录验证日志；单环境测得的计数与耗时遵循[性能结论的规则](testing/benchmarks.md#rules-for-performance-claims)。

## 面向编码 Agent 的技能 {#skills-for-coding-agents}

面向本仓库的 Agent 技能存放在 `.agents/skills/`（`.claude/skills` 软链至此）：

- `create-pr`：整理 Pull Request，并披露 <TechGo /> API、<KubernetesCRD /> 字段、CLI 命令与线上格式的调用方可见变更。
- `use-testify`：使用 `testify` 编写 <TechGo /> 单元测试的规范。
- `use-buf` 与 `use-buf-plugins`：维护 `apis/proto/` 与 `buf*.yaml` 的工作流。
- `alint-style-miner`：将反复出现的评审意见提炼并校准为 [alint](tools/alint.md) 规则。
