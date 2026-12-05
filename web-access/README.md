# Web Access

为 Pigo 添加公开网页搜索。搜索结果包含来源标题、链接和摘录。搜索词和查询目标会发送给 Exa 托管的 MCP 服务。使用此包无需 Exa API Key。

## 安装

使用支持平台专用包的 Pigo，按版本安装。

```sh
pigo package install github:jiangbo202/pigo-extensions/web-access@1.0.0
pigo package list
```

发行包内含 Go 编译的搜索程序，覆盖 macOS 和 Linux 的 x86-64 与 ARM64，无需安装 Python 或 Go。安装器按 Pigo 可执行文件的架构选择归档。在 Apple Silicon 上运行 x86-64 版 Pigo 时，它会选择 `darwin_amd64`。遇到 `no package for` 时，查看该版本的 `SHA256SUMS` 和平台归档。

## 使用

在 Pigo 中输入「查一下 Go 的最新稳定版，并引用 go.dev 的来源」。搜索需要能访问 Exa 服务。用 `pigo package disable web-access` 停用该包。

[变更记录](CHANGELOG.md) · [通用构建与发布流程](../README.md#构建与发布)
