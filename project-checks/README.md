# Project Checks

用 `project-checks` Skill 查找项目已有的测试、静态检查和构建命令，复现失败，再用 `project-check-report` 模板整理检查结果。两者放在同一个通用包中，无需额外的扩展程序。

## 安装或升级到 1.0.1

```sh
pigo package install github:jiangbo202/pigo-extensions/project-checks@1.0.1
pigo package list
pigo --resources
```

确认 `project-checks@1.0.1` 显示为 `active`。资源列表中应同时出现 `skills` 下的 `project-checks` 和 `templates` 下的 `project-check-report`。如果只看到其中一项，请检查当前启用的包版本和运行时使用的配置目录。

## 复现失败

从项目目录启动 Pigo，输入下面的命令。

```text
/skill:project-checks 查找 CI 使用的测试命令，复现第一个失败，记录命令、退出码和错误位置。先不要修改代码。
```

Skill 会参考仓库说明、CI 配置和构建清单，优先运行范围最小的相关检查。执行命令仍需遵守当前工具权限和审批设置。需要修复时请明确说明，修复后会重跑失败项和受影响的测试。

## 离线预览报告模板

`target` 填写检查对象，`results` 填写已经观察到的命令和结果。下面的命令只渲染提示文本，不会运行测试或调用模型。

```sh
pigo --template project-check-report \
  --template-args '{"target":"示例项目","results":"go test ./... 通过；go vet ./... 未执行"}' \
  --preview-template
```

## 本地安装与停用

在扩展仓库根目录运行 `pigo package install "$PWD/project-checks"` 可安装本地版本。手动下载时使用 [1.0.1 发行文件](https://github.com/jiangbo202/pigo-extensions/releases/tag/project-checks-v1.0.1) 中的 `project-checks_1.0.1.tar.gz` 和 `SHA256SUMS`，所有平台共用同一份归档。运行 `pigo package disable project-checks` 会同时停用 Skill 和模板。

[变更记录](CHANGELOG.md) · [构建与发布](https://github.com/jiangbo202/pigo-extensions#构建与发布)
