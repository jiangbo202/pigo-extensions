# Web Access

在 Pigo 中搜索公开网页，返回来源标题、链接和摘录。工具名为 `web-access__search`。搜索由 Exa 托管的 MCP 服务提供，无需 Exa API Key。

## 安装或升级到 1.0.1

```sh
pigo package install github:jiangbo202/pigo-extensions/web-access@1.0.1
pigo package list
pigo --resources
```

确认列表中 `web-access@1.0.1` 的状态为 `active`，资源列表的 `extensions` 栏包含 `web-access`。安装默认启用该版本。要先安装再启用，可在安装命令末尾加 `--enable=false`，之后运行 `pigo package enable web-access@1.0.1`。停用请运行 `pigo package disable web-access`。

## 搜索示例

在 Pigo 中输入下面的请求。

> 用 Web Access 查找 Go 最近两个稳定版本的发布说明。优先使用 go.dev，列出发布日期并附上来源链接。

搜索词和查询目标会发送给 `mcp.exa.ai`。请只提供可公开的信息，不要包含密钥、内部地址、私有代码或客户数据。网页摘录可能不完整，重要结论请打开原文核对。

| 工具参数 | 用途 | 限制 |
| --- | --- | --- |
| `query` | 要搜索的内容 | 必填，最多 400 个字符 |
| `objective` | 要确认的事实和优先来源 | 必填，最多 600 个字符 |
| `limit` | 最多返回的结果数 | 可选，默认 4，范围 1–6 |

## 安装与连接排查

- 提示 `no package for` 时，核对 [1.0.1 发行文件](https://github.com/jiangbo202/pigo-extensions/releases/tag/web-access-v1.0.1) 中的归档和 `SHA256SUMS`。预编译程序支持 macOS 和 Linux 的 x86-64、ARM64，无需安装 Python 或 Go。安装器按 Pigo 可执行文件的架构选包。例如在 Apple Silicon 上运行 x86-64 版 Pigo 时会选择 `darwin_amd64`。
- 已启用但搜索超时时，检查当前网络能否访问 `https://mcp.exa.ai`。本地安装和资源检查不会发起搜索。

[变更记录](CHANGELOG.md) · [构建与发布](https://github.com/jiangbo202/pigo-extensions#构建与发布)
