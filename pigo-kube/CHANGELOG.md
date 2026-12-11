# 变更记录

## 1.1.0

- 新增可选的本地 kind 发版预演，支持启动、查询和取消。预演复用 rollout 证据采集并清理临时集群。

## 1.0.0

- 新增命名空间内 Deployment、ReplicaSet 和 Pod 的只读发版诊断，输出事件、状态和脱敏日志。
- 新增 Flux Kustomization、HelmRelease 和来源的状态与 revision 查询。
- 新增 Collector span 转发诊断，可选查询固定范围的 Prometheus 计数器。
