#!/usr/bin/env bash
set -euo pipefail

if [ "$#" -ne 1 ] || [ ! -x "$1" ]; then
  echo "Usage: bash scripts/smoke_packages.sh /path/to/pigo" >&2
  exit 2
fi
pigo="$(cd -- "$(dirname -- "$1")" && pwd)/$(basename -- "$1")"
cd -- "$(dirname -- "$0")/.."

scratch="$(mktemp -d)"
trap 'rm -rf -- "$scratch"' EXIT

for package in project-checks web-access mcp-adapter subagents pigo-memory pigo-compose pigo-kube; do
  version="$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1]))["version"])' "$package/package.json")"
  assets="$scratch/$package-assets"
  python3 scripts/build_release.py "$package-v$version" "$assets"
  (cd "$assets" && shasum -a 256 -c SHA256SUMS)

  case "$package" in
    project-checks) asset="${package}_${version}.tar.gz" ;;
    *) asset="${package}_${version}_$(go env GOHOSTOS)_$(go env GOHOSTARCH).tar.gz" ;;
  esac
  mkdir "$scratch/$package"
  tar -xzf "$assets/$asset" -C "$scratch/$package"
  "$pigo" --agent-dir "$scratch/agent" package install "$scratch/$package"
done

packages="$("$pigo" --agent-dir "$scratch/agent" package list)"
printf '%s\n' "$packages"
grep -Eq '^project-checks@[^[:space:]]+[[:space:]]+active' <<<"$packages"
grep -Eq '^web-access@[^[:space:]]+[[:space:]]+active' <<<"$packages"

grep -Eq '^mcp-adapter@[^[:space:]]+[[:space:]]+active' <<<"$packages"

grep -Eq '^subagents@[^[:space:]]+[[:space:]]+active' <<<"$packages"
grep -Eq '^pigo-memory@[^[:space:]]+[[:space:]]+active' <<<"$packages"
grep -Eq '^pigo-compose@[^[:space:]]+[[:space:]]+active' <<<"$packages"
grep -Eq '^pigo-kube@[^[:space:]]+[[:space:]]+active' <<<"$packages"

resources="$("$pigo" --agent-dir "$scratch/agent" --resources)"
grep -Eq '^extensions[[:space:]]+web-access[[:space:]]' <<<"$resources"
grep -Eq '^extensions[[:space:]]+mcp-adapter[[:space:]]' <<<"$resources"
grep -Eq '^extensions[[:space:]]+subagents[[:space:]]' <<<"$resources"
grep -Eq '^extensions[[:space:]]+pigo-memory[[:space:]]' <<<"$resources"
grep -Eq '^extensions[[:space:]]+pigo-compose[[:space:]]' <<<"$resources"
grep -Eq '^extensions[[:space:]]+pigo-kube[[:space:]]' <<<"$resources"
grep -Eq '^skills[[:space:]]+project-checks[[:space:]]' <<<"$resources"
grep -Eq '^templates[[:space:]]+project-check-report[[:space:]]' <<<"$resources"
preview="$("$pigo" --agent-dir "$scratch/agent" --template project-check-report \
  --template-args '{"target":"smoke target","results":"go test ./... passed"}' --preview-template)"
grep -Fq 'project checks for smoke target' <<<"$preview"
grep -Fq 'go test ./... passed' <<<"$preview"

handshake="$(printf '%s\n' '{"id":1,"method":"initialize","params":{"protocol_version":1}}' |
  "$scratch/web-access/extensions/web-access/search")"
python3 -c 'import json, sys; reply = json.load(sys.stdin); assert reply == {"id": 1, "result": {"protocol_version": 1, "extension_id": "web-access"}}, reply' <<<"$handshake"
python3 scripts/smoke_mcp_adapter.py "$pigo" "$scratch/agent"
python3 scripts/smoke_subagents.py "$pigo" "$scratch/agent"
python3 scripts/smoke_memory.py "$pigo" "$scratch/agent"
python3 scripts/smoke_review.py "$pigo" "$scratch/agent"
python3 scripts/smoke_compose.py "$pigo" "$scratch/agent"
python3 scripts/smoke_kube.py "$pigo" "$scratch/agent"
echo "Verified Pigo package installation, resources, template rendering, and extension handshake."
