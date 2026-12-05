# Pigo 扩展包

简体中文 · [English](README.en.md)

这里是 Pigo 的独立扩展包仓库。Pigo 主项目提供 `pigo` 命令、模型和会话运行时，以及扩展加载器。本仓库提供可单独安装、启用和升级的工具、Skill 与模板。安装扩展时使用已有的 Pigo CLI。 [Pigo 主项目](https://github.com/jiangbo202/pigo) · [Pigo 安装指南](https://github.com/jiangbo202/pigo/blob/main/docs/install.md)

## 扩展包

| 扩展包 | 用途 |
| --- | --- |
| [Web Access](web-access/package.json) | 为 Pigo 添加公开网页搜索，并返回来源标题、链接和摘录。 |
| [Project Checks](project-checks/package.json) | 提供项目检查技能和报告模板，帮助定位测试命令、复现失败并汇报结果。 |

## Web Access 的运行环境

本仓库保存 Web Access 的 Go 源码。发布 `web-access@1.0.0` 时，GitHub Actions 会编译 `search` 可执行文件，并将它打入 GitHub Release 的平台安装包（`.tar.gz`）。安装包覆盖 macOS 和 Linux 的 x86-64、ARM64。通过 Pigo 安装这些发布包无需安装 Python 或 Go。

搜索需要访问 Exa 托管的 MCP 服务。搜索词和查询目标会发送给 Exa，无需 Exa API Key。

请使用支持按平台选择扩展包的 Pigo。安装器按 **Pigo 可执行文件**的系统和架构选择归档。例如，在 Apple Silicon 上运行 x86-64 版 Pigo 时，会选 `darwin_amd64`。如果提示 `no package for`，请检查对应 Release 的 `SHA256SUMS` 和平台归档。

Python 3.11+ 和 Go 1.25+ 是从源码构建发行包时的依赖。

## 安装

先安装 Pigo，并用 `pigo package --help` 确认包管理命令可用。等本仓库的公开 GitHub Release 发布后，把 `OWNER/REPO` 换成实际发布这些扩展的仓库路径。

```sh
repo='OWNER/REPO'
pigo package install "github:$repo/web-access@1.0.0"
pigo package install "github:$repo/project-checks@1.0.0"
pigo package list
```

在本仓库根目录也可直接从源码安装 Project Checks。

```sh
pigo package install ./project-checks
```

默认安装到用户范围，启用该版本并授权其可执行工具。要将扩展安装到可信项目范围，在目标项目目录执行安装命令并加上 `--local`。此时如果从源码安装，请使用扩展包目录的绝对路径。用 `pigo package list` 查看状态，或用 `pigo package disable web-access` 停用网页搜索。

验证全新安装时，可以用 `test_dir="$(mktemp -d)"` 创建临时目录，并为安装、查看和试用命令统一加上 `pigo --agent-dir "$test_dir"`。已有的 Pigo 配置、会话和扩展会保留在原目录。

## 使用

- 想试用 **Web Access**，可以在 Pigo 中输入「查一下 Go 的最新稳定版，并引用 go.dev 的来源」。
- **Project Checks** 提供检查 Skill 和报告模板。在 Pigo 中输入 `/skill:project-checks 检查当前项目有哪些测试，并复现失败`。Pigo 根据 Skill 找到项目已有的命令，并按当前工具权限和审批设置执行。

安装 Project Checks 后，可以离线预览报告模板。下面的命令只展开模板中的示例数据。

```sh
pigo --template project-check-report \
  --template-args '{"target":"示例项目","results":"go test ./... 通过"}' --preview-template
```

## 构建与发布

每个包的 `package.json` 记录版本和随包静态文件的 SHA-256。添加或修改随包静态文件时，一并更新清单。构建脚本需要 Python 3.11 或更新版本。构建 Web Access 还需要 Go 1.25 或更新版本。输出目录必须尚不存在。

```sh
python3 scripts/build_release.py web-access-v1.0.0 dist/web-access-1.0.0
(cd dist/web-access-1.0.0 && shasum -a 256 -c SHA256SUMS)
```

如需在本地安装候选包，选择与 Pigo 二进制平台一致的归档。以下以 Apple Silicon 为例。

```sh
mkdir -p dist/web-access-local
tar -xzf dist/web-access-1.0.0/web-access_1.0.0_darwin_arm64.tar.gz -C dist/web-access-local
pigo package install ./dist/web-access-local
```

PR 检查会运行 Web Access 的单测和竞态检测，构建两个候选包，并用 Pigo 的 `main` 分支验证安装、资源发现、报告预览和协议握手。可用本地 Pigo 二进制运行同一套离线包验收。

```sh
bash scripts/smoke_packages.sh ../pigo/pigo
```

推送与清单一致的 `PACKAGE-vVERSION` 标签，例如 `web-access-v1.0.0` 或 `project-checks-v1.0.0`。工作流创建同名 GitHub Release，上传归档及 `SHA256SUMS`。Web Access 每个平台发布一个 `PACKAGE_VERSION_GOOS_GOARCH.tar.gz` 归档，构建时将二进制的 SHA-256 写入包清单。Project Checks 使用通用归档 `PACKAGE_VERSION.tar.gz`。 [PR 验收](.github/workflows/ci.yml) · [发布工作流](.github/workflows/release.yml) · [Pigo 扩展开发指南](https://github.com/jiangbo202/pigo/blob/main/docs/extensions.md)

本仓库采用 MIT 许可。 [LICENSE](LICENSE)
