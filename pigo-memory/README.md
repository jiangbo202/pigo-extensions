# Pigo Memory

在 Pigo 会话之间保存可复用的项目经验，例如已经验证的构建命令、设计决定和用户明确提出的项目偏好。每条笔记带上来源，查询时按关键词匹配笔记和来源。

## 构建与安装

在 `pigo-extensions/` 目录运行以下命令。示例使用同一工作区里已构建的 `../pigo/pigo`。单独检出扩展仓库时，把 `pigo_bin` 改为支持会话后台复盘的 Pigo 的绝对路径。构建需要 Go 1.25 或更新版本，以及 Python 3.11 或更新版本。

```sh
scratch="$(mktemp -d)"
pigo_bin="$(cd ../pigo && pwd)/pigo"
python3 scripts/build_release.py pigo-memory-v0.3.1 "$scratch/assets"
mkdir "$scratch/package"
tar -xzf "$scratch/assets/pigo-memory_0.3.1_$(go env GOHOSTOS)_$(go env GOHOSTARCH).tar.gz" -C "$scratch/package"
"$pigo_bin" package install "$scratch/package"
"$pigo_bin" package list
```

上述命令适用于与 `go env` 的宿主平台一致的 Pigo。为其他架构构建或安装时，选择对应的 `darwin` 或 `linux` 归档。

安装默认启用该版本。若想先安装，给安装命令加 `--enable=false`，以后用 `pigo package enable pigo-memory@0.3.1` 启用。

## 使用

- 在项目里启动 Pigo，说「用 `pigo-memory__remember` 记住，终端交互用 Go 的伪终端夹具验收。来源是我刚确认的项目约定。」保存使用 Pigo 的写入权限设置。非交互模式需要启用 `--allow-write`。
- 在同一工作目录开一个新会话，说「用 `pigo-memory__recall` 查一下终端交互怎么验收。」结果包含笔记 ID、来源和宿主提供的会话 ID。

笔记保存在当前工作目录的 `.pigo/memory/`。首次保存会为该目录创建忽略规则，避免将新笔记加入 Git。同一项目从不同子目录启动时，各目录有各自的笔记。可以在该目录查看或删除单条 JSON 笔记。停用扩展用 `pigo package disable pigo-memory`。

Pigo Memory 按需检索本地笔记。旧对话原文仍通过 Pigo 的 `/resume` 查看。使用托管模型时，记忆工具的参数和查询结果会进入当前模型请求。

## 整理成主题页

先用 `pigo-memory__recall` 找到相关笔记，再请 Pigo 用 `pigo-memory__organize` 为这些笔记写一页短摘要。主题页保留原笔记的 ID，也可以链接到已有的相关主题。用 `pigo-memory__topic` 列出或打开主题页，用 `recall` 查找来源笔记。更新同名主题会替换该主题页。

## 为后续请求选定记忆

在项目目录单独运行 `pigo --trust-workspace`。在同一目录启动 Pigo，明确要求用 `pigo-memory__startup` 选择你指定的笔记，可选一到三条。选择总长上限为 1850 字节。支持扩展项目上下文的 Pigo 会在后续请求中自动提供这些笔记和来源，包括恢复会话后的请求。

用 `pigo-memory__startup` 的 `clear: true` 清除选择，笔记仍可查询。Pigo 把选中的内容作为历史参考发送给当前模型，提示快照保留所用参考以便追查。

## 自动复盘

在兼容的 Pigo 中安装并启用 `pigo-memory` 后，正常启动终端或 RPC 会话即可开启自动复盘。会话累计至少三个成功请求时满足首次触发条件，以后同一会话需要再完成至少三个成功请求。后台繁忙时会跳过本次触发，后续请求可以再次尝试。一次性 `-p`、无会话模式和只读会话跳过复盘。关闭终端或 RPC 进程会取消尚未完成的复盘。

复盘会向当前配置的模型发送最多六轮的少量对话文字、工具状态和部分已有笔记，并占用模型额度。Pigo 会脱敏已知凭据，工具原始输出和附件不随复盘发送。自动复盘随包启用，选定笔记的自动注入另由上节的项目可信设置和显式选择控制。

试用时可以在同一个持久会话连续完成三个请求，再说「用 `pigo-memory__reviews` 查看复盘草稿和出处」。如果没有建议，工具会显示没有草稿或已完成的复盘次数。草稿按工作目录保存在用户配置目录下的 `extension-reviews/pigo-memory/`，默认位于 `~/.pigo/agent/` 之下。经用户确认，可以用 `remember` 保存建议，或用 `organize` 更新主题页。运行 `pigo package disable pigo-memory` 停止发起后续复盘，已有草稿和笔记仍保存在本地。

[变更记录](CHANGELOG.md) · [扩展构建与发布](../README.md#构建与发布)
