# Pigo Compose

在 Pigo 里诊断当前工作目录的 Docker Compose 服务。扩展提供容器状态、有限的脱敏日志、配置校验和服务联通诊断。你可以让 Pigo 把故障证据和修复建议一起列出，再用 Pigo 的文件工具审查并应用修改。

## 构建与安装

在 `pigo-extensions/` 中运行以下命令。构建需要 Go 1.25 和 Python 3.11 或更新版本。示例使用同一工作区里已构建的 Pigo。

```sh
scratch="$(mktemp -d)"
pigo_bin="$(cd ../pigo && pwd)/pigo"
python3 scripts/build_release.py pigo-compose-v0.2.0 --check
python3 scripts/build_release.py pigo-compose-v0.2.0 "$scratch/assets"
mkdir "$scratch/package"
tar -xzf "$scratch/assets/pigo-compose_0.2.0_$(go env GOHOSTOS)_$(go env GOHOSTARCH).tar.gz" -C "$scratch/package"
"$pigo_bin" package install "$scratch/package"
```

发行包含 macOS 和 Linux 的 x86-64、ARM64 版本。架构以 Pigo 可执行文件为准。安装默认启用扩展，也可加 `--enable=false` 后再运行 `pigo package enable pigo-compose@0.2.0`。

状态和日志需要可访问的本地 Docker Engine Unix 套接字 `/var/run/docker.sock`。扩展按容器的 Compose 工作目录标签限定范围。在 Compose 指定的项目目录启动 Pigo。若同一目录用过多个项目名，可在查询中指定 `project`。配置校验需要 Docker CLI 和支持 `config --no-env-resolution` 的 Compose 插件。

## 使用

在项目目录用 `pigo --permissions review` 启动，试试这样问：

> 应用启动失败。用 `pigo-compose__status` 找到故障服务，再用 `pigo-compose__logs` 查看最近 30 行日志。先列出证据和最小修复建议。

| 工具 | 结果 |
| --- | --- |
| `pigo-compose__status` | 当前项目的运行中和已停止的服务容器，以及可读到的健康状态和退出码。 |
| `pigo-compose__logs` | 指定服务最近的日志。默认每个容器 50 行，最多 100 行，最多三个容器，并限制输出大小。 |
| `pigo-compose__validate` | 校验工作目录中的 Compose YAML。默认读取标准文件及一个默认 override。传入 `file` 时只校验指定的相对路径。 |
| `pigo-compose__connectivity` | 比较 `from` 和 `to` 服务，报告容器状态、共享网络、目标网络别名以及容器端口与宿主机映射。 |

配置校验使用本地 `.env` 插值，输出校验结果和常见错误类别。服务 `env_file` 的内容、`include`、`extends` 和 `label_file` 超出第一版的校验范围。状态和日志查询与配置校验独立，因此配置损坏时仍可查看已有容器。

状态查询保留来自 Docker 的实际观测结果。配置校验通过后，仍需通过服务状态确认容器是否健康。用 Pigo 的 `/changes` 查看对 Compose 文件的改动，需撤销时使用 `/undo ID --apply`。

日志会过滤常见的密码、令牌、认证头和私钥格式。脱敏采用规则匹配，适合查询可交给当前模型处理的日志。停用扩展用 `pigo package disable pigo-compose`。

在项目目录里可问「用 `pigo-compose__connectivity` 看 `api` 和 `db` 是否共享网络，以及容器内应使用哪个端口」。结果来自 Docker 已观测的网络拓扑，不做主动 DNS 或 TCP 探测。

## 验证

在包目录执行 `go test -race ./...`，可验证项目范围、日志脱敏、状态输出和不安全配置引用的拒绝行为。扩展仓库的 `scripts/smoke_packages.sh` 还会通过已安装的 Pigo 测试配置校验。可设置 `PIGO_COMPOSE_SMOKE_DOCKER=1`，用已缓存的 `busybox:latest` 在本地创建一次性 Compose 夹具，验证退出状态、日志、网络拓扑以及有效和无效配置。

[变更记录](CHANGELOG.md) · [扩展构建与发布](../README.md#构建与发布)
