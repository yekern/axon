# AI Agent 指南生成（`axon agent:init` / `AGENTS.md` / Skill）

> 状态：已实现｜日期：2026-12-18
> 关联代码：`scaffold/agent.go`、`scaffold/agent_assets/`、`scaffold/scaffold.go`、`cmd/internal/axoncli/agent.go`
> 契约：[scaffold.md](scaffold.md)
> 取代：无｜被取代：无

## 1. 需求

### 背景与痛点

业务项目使用 `axon new` 生成后，AI 编码助手需要了解项目布局、命令、Provider/路由/生成器接线约定以及 `default` 与 `minimal` 模板的能力边界。当前没有项目级 agent 指南生成入口，用户需要手工维护 `AGENTS.md` 或反复解释框架用法，容易让助手按错模板开发、误用框架内部或遗漏验证命令。

### 目标 / 非目标

目标：

- 框架 CLI 新增 `axon agent:init`，在 Axon 项目根目录生成 `AGENTS.md`。
- `axon new` 生成的新项目默认包含 `AGENTS.md`（`default` / `minimal` 分别匹配各自模板）。
- 可选 `--skill` 生成 Agent Skill 格式的 `SKILL.md`；`--force` 覆盖已有文件。
- 支持生成项目（优先读取 `.axon.json`）与框架仓库本身（`go.mod` module 为 `github.com/yekern/axon`）。

非目标：

- 不调用模型、不联网、不生成业务代码或修改应用逻辑。
- 不自动探测运行时关闭的能力开关，按模板类型给出基线说明。
- 不做多工具私有配置合并、不做已有 `AGENTS.md` 的受管区块增量合并、不自动安装外部工具。
- 不替换项目 `README.md` 与 `examples/`；不新增权限码或服务端行为。

### 角色与权限

本地开发者或 AI 编码助手在项目根目录执行 CLI，仅写入当前项目内的指南文件；无权限码与远程访问。

### 可验收需求

- FR-01：`axon agent:init` 在 Axon 项目根目录生成 `AGENTS.md`；非 Axon 目录（缺少 `.axon.json` 且不是框架仓库/生成项目）返回明确错误且不写文件。
- FR-02：`axon new`（含 `--minimal`）默认生成 `AGENTS.md`；`default` 与 `minimal` 内容分别描述各自真实可用的命令、目录与约定，`minimal` 不宣称不存在的分层/生成器/维护命令。
- FR-03：`AGENTS.md` 写入项目实际 module、应用名、模板类型、框架版本（可得时）、常用命令、目录与扩展点、验证命令；框架仓库模式写入框架开发约束、验证命令与文档/任务入口。
- FR-04：`--skill` 额外生成符合 Agent Skill 格式的 `SKILL.md`（含 `name: axon` 与 `description` frontmatter）；默认输出到 `.claude/skills/axon/SKILL.md`，`--skill-dir` 可覆盖目录；仅传 `--skill-dir` 不传 `--skill` 时报错。
- FR-05：目标文件已存在时默认拒绝并报错，不写任何目标文件；传 `--force` 才覆盖。多个目标先全部预检、全部渲染成功后再原子写入。
- FR-06：项目识别顺序：`.axon.json`（模板/module/appName/框架版本）→ `go.mod` module 为 `github.com/yekern/axon` 的框架仓库 → 兼容旧生成项目（`DetectProject` + `go.mod` 版本）；`.axon.json` 损坏或模板未知时报错。

### 边界与失败

- `--skill` 输出目录为相对路径时相对项目根；绝对路径按原样使用；空目录报错。
- 目标路径是目录时报错；写入沿用临时文件 + rename 的原子写；`axon new` 仍在临时目录内渲染 `AGENTS.md`，失败不留下目标或临时目录。
- 不创建 `go.mod`/`app/` 等项目结构，不修改 `.axon.json`。

## 2. 设计

- 内嵌模板：`scaffold/agent_assets/{default,minimal,framework}/{AGENTS.md,SKILL.md}.tmpl`，通过 `embed.FS` 打入框架，不依赖框架源码目录或网络。
- 生成器：`scaffold.GenerateAgentGuide(dir, AgentGuideOptions{Force, Skill, SkillDir}) ([]string, error)` 负责项目识别、目标预检、渲染与原子写入；`scaffold.generateWithTemplate` 在临时目录内额外渲染 `AGENTS.md`，使 `axon new` 与 `agent:init` 共用同一模板。
- CLI：`cmd/internal/axoncli/agent.go` 注册 `agent:init`（`--force`、`--skill`、`--skill-dir`），由 `NewRootCommand` 与 `new`/`make` 同级挂载。
- Skill 默认路径：`.claude/skills/axon/SKILL.md`；框架仓库模式默认同名 skill，内容面向 Axon 框架开发。

## 3. 验收

| 编号 | 场景 | 预期 | 证据 |
|---|---|---|---|
| AC-01 | `axon new` 默认模板 | 生成 `AGENTS.md`，含 module/应用名/default 模板/命令/扩展点 | `go test ./scaffold -run TestGenerateAgentGuide -count=1` |
| AC-02 | `axon new --minimal` | 生成 minimal 版 `AGENTS.md`，不包含默认模板的分层/`axon make`/迁移命令宣称 | 同上 |
| AC-03 | `axon agent:init --force --skill` | 生成 `AGENTS.md` 与 `.claude/skills/axon/SKILL.md`（含 frontmatter） | `go test ./cmd/internal/axoncli -run TestAgentInitCommand -count=1` |
| AC-04 | 目标已存在 / skill 冲突 | 未传 `--force` 报错且不改文件；skill 冲突时不产生 `AGENTS.md` | `go test ./scaffold -run TestGenerateAgentGuide -count=1` |
| AC-05 | 框架仓库 `go.mod` | 生成框架开发版 `AGENTS.md`（含 `scripts/verify-release.sh`、`docs/project/tasks.md`） | 同上 |
| AC-06 | 非 Axon 目录 / 损坏 metadata | 返回明确错误且不写文件 | 同上 |
| AC-07 | 全仓静态检查与 CLI 冒烟 | `go build ./...`、`go vet ./...`、`go test ./scaffold ./cmd/internal/axoncli -count=1` 通过；`axon new` + `agent:init`（拒绝覆盖 / `--force --skill`）在临时项目验证通过 | 2026-12-18 已执行：`go build ./...`、`go vet ./...`、`go test ./scaffold ./cmd/internal/axoncli -count=1` 均通过；CLI 冒烟输出 `wrote AGENTS.md` / `wrote .claude/skills/axon/SKILL.md` |

## 4. 未决问题

| 编号 | 问题 | 默认决策 | 确认 |
|---|---|---|---|
| Q-01 | 生成对象 | 业务项目为主（`axon new` 自带 + `axon agent:init` 补齐），框架仓库也可执行同命令 | 2026-12-18 用户确认「按默认来」 |
| Q-02 | 文件形态 | 默认生成 `AGENTS.md`；`--skill` 可选生成 `SKILL.md` | 同上 |
| Q-03 | 命令名 | `axon agent:init` | 同上 |
| Q-04 | 已有文件策略 | 默认拒绝覆盖，`--force` 才覆盖 | 同上 |

## 5. 开发任务（对应 `docs/project/tasks.md` T149）

| 切片 | 行为 | 文件 | 验收线 | 状态 |
|---|---|---|---|---|
| T149-1 | 内嵌模板与 `GenerateAgentGuide`（识别、预检、渲染、原子写） | `scaffold/agent.go`、`scaffold/agent_assets/**` | `go test ./scaffold -run TestGenerateAgentGuide -count=1` | 已实现 |
| T149-2 | `axon new` 默认产出 `AGENTS.md` | `scaffold/scaffold.go`、现有模板测试 | `go test ./scaffold -run 'TestGenerate|TestGenerateMinimalTemplate' -count=1` | 已实现 |
| T149-3 | CLI `agent:init` 与文档/索引/任务 | `cmd/internal/axoncli/agent.go`、`cli.go`、文档 | `go test ./cmd/internal/axoncli -count=1` + CLI 冒烟 | 已实现 |
