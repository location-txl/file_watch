# Repository Guidelines

> 本仓库为 `dir_watch`：监听目录变更并向 stdout 输出 JSON Lines（JSONL）事件流的命令行工具。

## 项目结构与模块组织

- `main.go`：CLI 入口与核心逻辑（目录监听、递归、去抖/合并、JSONL 输出）。
- `README.md`：使用说明 + JSONL 协议（字段、事件优先级、默认行为）；协议/行为变更必须同步更新。
- `go.mod` / `go.sum`：Go module（依赖 `github.com/fsnotify/fsnotify`）；Go 版本以 `go.mod` 为准（当前 `go 1.25`）。
- 构建产物（如 `dir_watch`、`*.exe`）不应提交到 git；保持仓库干净（`.gitignore` 已覆盖常见产物）。

## 构建、测试与本地开发命令

```bash
go build -o dir_watch .
```
构建二进制（在仓库根目录产物）。

```bash
go run . -debounce 200ms /path/to/dir
```
本地运行（不产出需要提交的二进制）。

```bash
go test ./...
go vet ./...
```
运行测试（如后续新增）与基础静态检查。

## 代码风格与命名约定

- 统一使用 `gofmt`：提交前执行 `go fmt ./...`（或 `gofmt -w main.go`）。
- 反对过度抽象：优先小函数/清晰命名，保持单模块、易读、易改。
- CLI flags 使用 `kebab-case`（如 `-follow-symlinks`），并保持 `-h/--help` 与 `README.md` 一致。
- 输出约定：stdout 只输出 JSONL（每行一个 JSON）；调试/错误信息写到 stderr，避免污染事件流。
- 将 JSONL 视为稳定契约：`v` 必须向后兼容；优先新增字段，避免改变既有字段语义；破坏性变更需明确升级策略。

## 测试指南

- 使用标准库 `testing`，测试文件命名为 `*_test.go` 并就近放置。
- 文件系统场景优先 `t.TempDir()` + 表驱动测试。
- 避免依赖 OS 事件时序的脆弱断言：聚合/解析/优先级等纯逻辑应有稳定单测，端到端 watcher 测试谨慎添加。
- 可选自检：并发相关改动建议额外跑一次 `go test -race ./...`（本地环境支持时）。

## 提交前快速自检

```bash
go fmt ./...
go test ./...
go vet ./...
```

## 提交与 Pull Request 规范

- 提交信息保持简短、聚焦（参考历史：`init commit`、`first version`），一次提交解决一个问题。
- PR 描述需包含：行为变化说明、可复现的 CLI 示例；如影响 JSONL 协议必须明确兼容/升级策略。
- 新增依赖需给出理由，尽量保持依赖最小化。

## 版本与兼容性

- `-version` 输出来自 `main.go` 内的 `versionString()`；发布/破坏性变更时需同步更新版本与 `README.md`。
- 时间戳与路径等输出字段属于外部契约：变更前先考虑对下游消费者的影响与迁移成本。

## 配置与安全提示

- 禁止通过设置 `GOCACHE` / `GOMODCACHE`（例如指向仓库内 `.gocache/`、`.gomodcache/`）来规避权限或沙箱限制；如遇环境权限问题，请在本机正确配置 Go 环境或按流程申请权限。
