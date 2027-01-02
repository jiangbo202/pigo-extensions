# Pigo 扩展包

简体中文 · [English](README.en.md)

Pigo 扩展包可以单独安装、启用和升级。每个包在自己的 `package.json` 中维护版本，在包目录中维护 README 和 CHANGELOG。 [Pigo 主项目](https://github.com/jiangbo202/pigo) · [Pigo 安装指南](https://github.com/jiangbo202/pigo/blob/main/docs/install.md)

| 扩展 | 用途 | 文档 |
| --- | --- | --- |
| Web Access | 搜索公开网页并返回来源。 | [安装和使用](web-access/README.md) · [变更记录](web-access/CHANGELOG.md) |
| Project Checks | 查找项目检查命令、复现失败并汇报。 | [安装和使用](project-checks/README.md) · [变更记录](project-checks/CHANGELOG.md) |
| MCP Adapter | 按需发现并调用已授权的 MCP 工具。 | [安装和使用](mcp-adapter/README.md) · [变更记录](mcp-adapter/CHANGELOG.md) |
| Subagents | 委派只读任务，执行并行、串行和后台工作流。 | [安装和验证](subagents/README.md) · [变更记录](subagents/CHANGELOG.md) · [Pi 兼容性](subagents/COMPATIBILITY.md) |
| Pigo Memory | 保存和按需查找带来源的项目笔记。 | [构建和使用](pigo-memory/README.md) · [变更记录](pigo-memory/CHANGELOG.md) |
| Pigo Compose | 查看当前工作目录的 Compose 服务状态、脱敏日志、配置校验和服务联通证据。 | [构建和使用](pigo-compose/README.md) · [变更记录](pigo-compose/CHANGELOG.md) |
| Pigo Kube | 排查 Kubernetes 发版、Flux 同步和 Collector span 转发，支持本地 kind 发版预演。 | [构建和使用](pigo-kube/README.md) · [变更记录](pigo-kube/CHANGELOG.md) |

## 安装与管理

在各包的 README 中查看安装命令、运行要求和使用示例。Pigo 默认安装到用户范围并启用该版本。支持项目安装的包可在可信项目中使用 `--local`。在安装命令中传入本地包路径时，使用绝对路径可避免路径随工作目录变化。

这些包均可按需安装。Subagents 1.2.0 配合支持自动启动的宿主时，提交后台任务会按需启动 worker，空闲 30 秒后自动退出。新版 Pigo 提供通用的 `/extension-tasks` 面板与会话通知接口。

用 `pigo package list` 查看状态，用 `pigo package disable ID` 停用扩展。验证全新安装时，可以使用 `test_dir="$(mktemp -d)"`，并把安装和试用命令都指向 `pigo --agent-dir "$test_dir"`。

## 构建与发布

发布某个包时，更新该包的 `package.json`、可执行扩展的 `extension.json`，以及该包的 CHANGELOG。在 README 中维护当前的安装示例。其他包按各自的版本发布。

`package.json` 的 `files` 记录随包文件的 SHA-256，包括包内的 README 和 CHANGELOG。修改随包文件后，同步更新校验值。构建脚本需要 Python 3.11 或更新版本。构建 Go 扩展还需要 Go 1.25 或更新版本。输出目录应尚未存在。

```sh
python3 scripts/build_release.py mcp-adapter-v1.0.0 --check
python3 scripts/build_release.py mcp-adapter-v1.0.0 dist/mcp-adapter-1.0.0
(cd dist/mcp-adapter-1.0.0 && shasum -a 256 -c SHA256SUMS)
bash scripts/smoke_packages.sh ../pigo/pigo
```

本地安装时，先把与 Pigo 可执行文件平台匹配的归档解压到空目录，再将该目录传给 `pigo package install`。可执行扩展使用平台归档 `PACKAGE_VERSION_GOOS_GOARCH.tar.gz`，Project Checks 使用通用归档 `PACKAGE_VERSION.tar.gz`。

推送到 `main`、提交 PR 或手动运行 [CI](.github/workflows/ci.yml) 时，Linux 会分别使用 Pigo 主分支和最新正式版检查全部扩展。可执行扩展为 macOS 和 Linux 分别生成 x86-64、ARM64 归档。Project Checks 使用单个通用归档。

推送与清单一致的 `PACKAGE-vVERSION` 标签后，[发布工作流](.github/workflows/release.yml) 会验证完整的归档列表、SHA-256、包内清单、文件和可执行文件架构，并用 Pigo 最新正式版在 Linux 上安装验证。通过后自动发布归档和 `SHA256SUMS`，下载全部资产并逐字节比对。macOS 原生安装验证并行执行，排队或失败不会阻塞发布。重跑时只比对已有 Release，不覆盖文件。

本地验收已下载的版本时，将该标签对应的全部归档和 `SHA256SUMS` 放入单独的空目录，检出该版本源码，执行 `bash scripts/smoke_release.sh PACKAGE-vVERSION /path/to/assets /path/to/pigo`。 [Pigo 扩展开发指南](https://github.com/jiangbo202/pigo/blob/main/docs/extensions.md)

打标签前先运行 `--check`。它会验证版本和随包文件校验值。对于 Go 扩展，它也会检查 `extension.json` 的版本和可执行入口。发布工作流在编译前执行同样的检查。

本仓库采用 MIT 许可。 [LICENSE](LICENSE)
