# Pigo Kube

通过 Pigo 排查 Kubernetes 发版、Flux 同步和 OpenTelemetry Collector 的 span 转发。扩展读取指定命名空间的证据，可让 Pigo 对照仓库里的 Helm values 或 YAML 提出修改，再用 `/changes` 审查由文件工具产生的改动。

## 构建与安装

在 `pigo-extensions/` 目录运行。构建需要 Go 1.25、Python 3.11 和已构建的 Pigo。

```sh
scratch="$(mktemp -d)"
pigo_bin="$(cd ../pigo && pwd)/pigo"
python3 scripts/build_release.py pigo-kube-v1.0.0 "$scratch/assets"
mkdir "$scratch/package"
tar -xzf "$scratch/assets/pigo-kube_1.0.0_$(go env GOHOSTOS)_$(go env GOHOSTARCH).tar.gz" -C "$scratch/package"
"$pigo_bin" package install "$scratch/package"
```

在 Pigo 的 agent 目录创建 `pigo-kube.json`。默认目录为 `~/.pigo/agent/`，使用 `--agent-dir` 时放到指定目录。安装默认启用扩展，停用用 `pigo package disable pigo-kube`。

```json
{
  "kubeconfig": "/absolute/path/to/read-only-kubeconfig",
  "context": "staging-readonly",
  "namespace": "checkout",
  "prometheus_url": "https://prometheus.example.com"
}
```

`prometheus_url` 可省略。Kubernetes 和 Prometheus 使用 HTTPS，也支持用于本地开发的数字回环地址 HTTP。kubeconfig 支持直接凭据，例如客户端证书或 token。需将其配置为可验证的 TLS，扩展不调用 exec 插件、外部 auth-provider 或 kubeconfig 代理。Prometheus 使用已配置的 URL 和系统 CA，暂未接入 Prometheus 身份认证。工具参数只接受资源名，连接目标、命名空间及指标端点由此文件固定。

## 使用

| 工具 | 输入与证据 |
| --- | --- |
| `pigo-kube__rollout` | 传入 `deployment`。读取所需与实际副本数、目标镜像和就绪探针端口、控制器条件、按 UID 关联的 ReplicaSet 和 Pod，以及近期事件和少量容器日志。崩溃重启时优先取上一轮日志。 |
| `pigo-kube__flux` | 传入 `kustomization`、`helm_release` 或两者。读取 Flux 条件、Git 路径、revision 和同命名空间来源的 artifact 状态。支持 Kustomization v1、HelmRelease v2 和 Source API v1。 |
| `pigo-kube__collector` | 传入 Collector 的 `deployment`。在 Kubernetes 证据之外查询最近十分钟的 span 接收、拒绝、导出及导出失败计数。Prometheus 需要按 Kubernetes `namespace` 和 `pod` 标签保留 Collector 内部指标，计数器名称支持可选的 `_total` 后缀。 |

在工作目录里运行 Pigo，可以问「用 `pigo-kube__rollout` 查 checkout Deployment 卡在哪里。把最相关的事件及日志列出来，再找到仓库里对应的 Helm values，先提建议。」修改经审查并由团队的发版流程应用后，可再问同一个问题复查。

扩展的集群请求仅使用 GET。日志和事件会限量，并按常见凭据格式脱敏。输出应作为不可信诊断数据处理。Pod 列表、事件和日志采集出现权限不足或超过范围时会标出缺口。Collector 的计数器增加量是估算；没有足够的样本会单独标明。导出失败表示观察到了发送失败，不等于最终数据丢失。

## Kubernetes 权限

给 kubeconfig 使用的身份绑定目标 namespace 的 Role。下面列出各工具需要的资源，角色可按团队使用的工具精简。

| API group | Resources | Verbs |
| --- | --- | --- |
| `apps` | `deployments` | `get` |
| `apps` | `replicasets` | `list` |
| 核心组 `""` | `pods`、`events` | `list` |
| 核心组 `""` | `pods/log` | `get` |
| `kustomize.toolkit.fluxcd.io` | `kustomizations` | `get` |
| `helm.toolkit.fluxcd.io` | `helmreleases` | `get` |
| `source.toolkit.fluxcd.io` | `gitrepositories`、`ocirepositories`、`buckets`、`helmrepositories`、`helmcharts` | `get` |

## 验证

在包目录运行 `go test -race ./...` 和 `go vet ./...`。扩展仓库的 `scripts/smoke_packages.sh` 使用本地模拟模型、Kubernetes 和 Prometheus API 验证实际 Pigo 安装及调用。可额外在临时 kind 集群验证镜像拉取失败、重启日志和 readiness 失败。先创建一个名为 `pigo-kube-*` 的临时 kind 集群，用单独的 kubeconfig，预先把 `busybox:latest` 加载到节点。之后用下面的命令执行验收。

```sh
PIGO_KUBE_KIND_CONFIG=/absolute/path/to/kind-kubeconfig bash scripts/smoke_packages.sh ../pigo/pigo
```

脚本在临时命名空间中创建故障夹具并在验收后删除该命名空间。

[变更记录](CHANGELOG.md) · [扩展构建与发布](../README.md#构建与发布)
