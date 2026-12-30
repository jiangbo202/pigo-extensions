#!/usr/bin/env bash
# Fetch one immutable version after resolving the latest stable release.
set -euo pipefail
base=https://github.com/jiangbo202/pigo/releases
version=$(curl -fsSL --retry 3 -o /dev/null -w '%{url_effective}' "$base/latest")
version=${version##*/}
[[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]
case "$(uname -s)-$(uname -m)" in
  Linux-x86_64) platform=linux_amd64 ;;
  Darwin-arm64) platform=darwin_arm64 ;;
  *) echo "No Pigo release for this runner" >&2; exit 1 ;;
esac
archive="pigo_${version}_${platform}.tar.gz"
target=${1:?Provide an output directory}
mkdir "$target"
cd "$target"
for file in SHA256SUMS "$archive"; do
  curl -fsSL --retry 3 --retry-all-errors -o "$file" "$base/download/$version/$file"
done
awk -v name="$archive" '$2 == name {print $1 "  " name}' SHA256SUMS | shasum -a 256 -c -
tar -xzf "$archive" "${archive%.tar.gz}/pigo"
mv "${archive%.tar.gz}/pigo" ./pigo
./pigo --version
