# Project Checks

提供项目检查 Skill 和报告模板。Pigo 可以用它找出项目已有的测试、lint 或构建命令，复现失败并汇报结果。

## 安装

```sh
pigo package install github:jiangbo202/pigo-extensions/project-checks@1.0.0
pigo package list
```

也可以在扩展仓库根目录从本地安装。

```sh
pigo package install ./project-checks
```

## 使用

在 Pigo 中输入 `/skill:project-checks 检查当前项目有哪些测试，并复现失败`。实际执行沿用 Pigo 的工具权限和审批设置。

用下面的命令离线渲染示例报告。

```sh
pigo --template project-check-report \
  --template-args '{"target":"示例项目","results":"go test ./... 通过"}' --preview-template
```

[变更记录](CHANGELOG.md) · [通用构建与发布流程](../README.md#构建与发布)
