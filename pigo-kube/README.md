# Pigo Kube

通过 Pigo 排查 Kubernetes 发版、Flux 同步和 OpenTelemetry Collector 的 span 转发。扩展读取指定命名空间的证据，可让 Pigo 对照仓库里的 Helm values 或 YAML 提出修改，再用 `/changes` 审查由文件工具产生的改动。

## 构建与安装

在 `pigo-extensions/` 目录运行。构建需要 Go 1.25、Python 3.11 和已构建的 Pigo。

```sh
scratch="$(mktemp -d)"
pigo_bin="$(cd ../pigo && pwd)/pigo"
python3 scripts/build_release.py pigo-kube-v1.1.0 "$scratch/assets"
mkdir "$scratch/package"
tar -xzf "$scratch/assets/pigo-kube_1.1.0_$(go env GOHOSTOS)_$(go env GOHOSTARCH).tar.gz" -C "$scratch/package"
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

`prometheus_url` 可省略。Kubernetes 和 Prometheus 使用 HTTPS，也支持用于本地开发的数字回环地址 HTTP。kubeconfig 支持直接凭据，例如客户端证书或 token。需将其配置为可验证的 TLS，扩展不调用 exec 插件、外部 auth-provider 或 kubeconfig 代理。Prometheus 使用已配置的 URL 和系统 CA，暂未接入 Prometheus 身份认证。现有集群的连接目标、命名空间及指标端点由此文件固定。

## 使用

| 工具 | 输入与证据 |
| --- | --- |
| `pigo-kube__rollout` | 传入 `deployment`。读取所需与实际副本数、目标镜像和就绪探针端口、控制器条件、按 UID 关联的 ReplicaSet 和 Pod，以及近期事件和少量容器日志。崩溃重启时优先取上一轮日志。 |
| `pigo-kube__flux` | 传入 `kustomization`、`helm_release` 或两者。读取 Flux 条件、Git 路径、revision 和同命名空间来源的 artifact 状态。支持 Kustomization v1、HelmRelease v2 和 Source API v1。 |
| `pigo-kube__collector` | 传入 Collector 的 `deployment`。在 Kubernetes 证据之外查询最近十分钟的 span 接收、拒绝、导出及导出失败计数。Prometheus 需要按 Kubernetes `namespace` 和 `pod` 标签保留 Collector 内部指标，计数器名称支持可选的 `_total` 后缀。 |

在工作目录里运行 Pigo，可以问「用 `pigo-kube__rollout` 查 checkout Deployment 卡在哪里。把最相关的事件及日志列出来，再找到仓库里对应的 Helm values，先提建议。」修改经审查并由团队的发版流程应用后，可再问同一个问题复查。

查看现有集群的三个诊断工具仅使用 GET。日志和事件会限量，并按常见凭据格式脱敏。输出应作为不可信诊断数据处理。Pod 列表、事件和日志采集出现权限不足或超过范围时会标出缺口。Collector 的计数器增加量是估算；没有足够的样本会单独标明。导出失败表示观察到了发送失败，不等于最终数据丢失。

## 本地发版预演

`pigo-kube__preview` 在本机启动临时 kind 集群，运行当前工作区的一份 YAML 和已存在于本地 Docker 的镜像。预演使用独立 kubeconfig 和 Docker 网络，部署结束后保留 rollout 报告并清理临时资源。

在 Pigo agent 目录创建独立的 `pigo-kube-preview.json`，为一个工作区启用预演。预演需要 Docker、kind 和 Pigo 的 Bash 工具权限。Docker 须提供本地 Unix socket `/var/run/docker.sock` 和 `docker image save --platform`。预先将与本机架构匹配的 kind 节点镜像放进本地 Docker，下面以 kind v0.31.0 的节点镜像为例。

```json
{
  "workspace": "/absolute/path/to/project",
  "kind": "/absolute/path/to/kind",
  "docker": "/absolute/path/to/docker",
  "node_image": "kindest/node:v1.35.0"
}
```

在该项目里向 Pigo 明确请求预演，例如「用 `pigo-kube__preview` 把本地镜像 `checkout:dev` 和 `deploy/preview.yaml` 跑一次预演」。也可以指定工具参数。

| 操作 | 参数与结果 |
| --- | --- |
| `start` | 传入相对路径 `manifest` 和本地镜像 `image`。立即返回后台任务 ID。 |
| `status` | 传入 `job`。在同一工作区查看进度、最终 rollout 证据和清理结果。 |
| `cancel` | 传入 `job`。停止后台预演并清理临时资源，随后用 `status` 确认结果。 |

当前支持一份 YAML 中的单容器 Deployment 和可选的 ClusterIP Service。扩展替换容器镜像，写入固定的预演命名空间，并设置 `imagePullPolicy: Never`。项目可先把 Helm 渲染成符合此范围的 YAML。预演对 Deployment 就绪最多等待 75 秒，后台任务总期限为五分钟，清理有单独的期限。退出会话后可在同一工作区凭任务 ID 查看报告。临时集群仍可运行应用代码，请只预演你信任的项目和本地镜像。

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

脚本在临时命名空间中创建故障夹具并在验收后删除该命名空间。若要通过已安装的 Pigo 验证本地预演的成功、失败和取消，用下列选项运行验收。Docker 需要事先缓存 `busybox:latest` 和上述节点镜像。

```sh
PIGO_KUBE_PREVIEW_KIND=/absolute/path/to/kind bash scripts/smoke_packages.sh ../pigo/pigo
```

[变更记录](CHANGELOG.md) · [扩展构建与发布](../README.md#构建与发布)
