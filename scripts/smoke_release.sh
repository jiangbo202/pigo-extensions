#!/usr/bin/env bash
set -euo pipefail
tag=$1
assets=$2
pigo=$3
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT
python3 scripts/verify_release.py "$tag" "$assets" --extract "$scratch/package"
agent="$scratch/agent"
"$pigo" --agent-dir "$agent" package install "$scratch/package"
package=${tag%-v*}
version=${tag##*-v}
"$pigo" --agent-dir "$agent" package list | awk -v id="$package@$version" '$1==id && $2=="active" {ok=1} END {exit !ok}'
case "$package" in
  pigo-compose) python3 scripts/smoke_compose.py "$pigo" "$agent" ;;
  pigo-kube) python3 scripts/smoke_kube.py "$pigo" "$agent" ;;
  pigo-memory)
    python3 scripts/smoke_memory.py "$pigo" "$agent"
    python3 scripts/smoke_review.py "$pigo" "$agent" ;;
  subagents) python3 scripts/smoke_subagents.py "$pigo" "$agent" ;;
  mcp-adapter) python3 scripts/smoke_mcp_adapter.py "$pigo" "$agent" ;;
  project-checks) "$pigo" --agent-dir "$agent" --resources | grep -E '^skills[[:space:]]+project-checks[[:space:]]' ;;
  web-access) "$pigo" --agent-dir "$agent" --resources | grep -E '^extensions[[:space:]]+web-access[[:space:]]' ;;
esac
