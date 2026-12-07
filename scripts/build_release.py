#!/usr/bin/env python3
"""Build the archives and checksum file for a tagged Pigo extension."""

import argparse
import hashlib
import io
import json
import os
from pathlib import Path
import re
import subprocess
import tarfile
import tempfile


TAG = re.compile(r"([A-Za-z0-9][A-Za-z0-9_-]{0,47}?)-v([0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?)")
ROOT = Path(__file__).resolve().parents[1]
GO_TARGETS = ("darwin_amd64", "darwin_arm64", "linux_amd64", "linux_arm64")
GO_ENTRIES = {
    "web-access": "extensions/web-access/search",
    "mcp-adapter": "extensions/mcp-adapter/mcp",
    "subagents": "extensions/subagents/scout",
    "pigo-memory": "extensions/pigo-memory/memory",
    "pigo-compose": "extensions/pigo-compose/compose-inspect",
    "pigo-kube": "extensions/pigo-kube/kube-inspect",
}


def sha256(path):
    with path.open("rb") as source:
        return hashlib.file_digest(source, "sha256").hexdigest()


def write_archive(asset, directory, manifest, executable=None, entry=None):
    files = manifest["files"]
    with tarfile.open(asset, "x:gz") as archive:
        if executable is None:
            archive.add(directory / "package.json", arcname="package.json", recursive=False)
        else:
            package = {**manifest, "files": {**files, entry: sha256(executable)}}
            data = (json.dumps(package, indent=2) + "\n").encode("utf-8")
            header = tarfile.TarInfo("package.json")
            header.size = len(data)
            header.mode = 0o644
            archive.addfile(header, io.BytesIO(data))
            archive.add(executable, arcname=entry, recursive=False)
        for name in sorted(files):
            archive.add(directory / name, arcname=name, recursive=False)


def check_tag(tag):
    match = TAG.fullmatch(tag)
    if not match or len(match[2]) > 48:
        raise ValueError("expected a tag in the form PACKAGE-vVERSION")
    package_id, version = match.groups()
    directory = ROOT / package_id
    manifest_path = directory / "package.json"
    if manifest_path.resolve() != manifest_path or not manifest_path.is_file():
        raise ValueError(f"missing package manifest for {package_id}")
    manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
    expected = f"{manifest.get('id')}-v{manifest.get('version')}"
    if tag != expected:
        raise ValueError(f"tag {tag!r} does not match {manifest_path.relative_to(ROOT)} (expected {expected!r})")
    files = manifest["files"]
    if not files or len(files) > 512:
        raise ValueError("invalid number of package files")

    for name, digest in files.items():
        if any(part in ("", ".", "..") for part in name.split("/")) or "\\" in name or name == "package.json":
            raise ValueError(f"invalid file path {name!r}")
        path = directory / name
        if path.resolve() != path or not path.is_file():
            raise ValueError(f"missing or nonregular package file {name!r}")
        if sha256(path) != digest.lower():
            raise ValueError(f"package checksum does not match {name!r}")

    if entry := GO_ENTRIES.get(package_id):
        extension_file = directory / Path(entry).with_name("extension.json")
        extension = json.loads(extension_file.read_text(encoding="utf-8"))
        if (extension.get("id") != package_id or extension.get("version") != version
                or extension.get("entry") != Path(entry).name):
            raise ValueError(f"{extension_file.relative_to(ROOT)} must match {tag!r} and entry {Path(entry).name!r}")
    return package_id, version, directory, manifest


def build(tag, output):
    package_id, version, directory, manifest = check_tag(tag)

    if output.exists():
        raise FileExistsError(f"output directory already exists: {output}")
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=output.parent) as temporary:
        stage = Path(temporary).resolve()
        assets = []
        if entry := GO_ENTRIES.get(package_id):
            executable = stage / Path(entry).name
            for target in GO_TARGETS:
                goos, goarch = target.split("_")
                env = dict(os.environ, GOOS=goos, GOARCH=goarch, CGO_ENABLED="0", GOWORK="off")
                subprocess.run(
                    ["go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", executable, "."],
                    cwd=directory, env=env, check=True,
                )
                executable.chmod(0o755)
                asset = stage / f"{package_id}_{version}_{target}.tar.gz"
                write_archive(asset, directory, manifest, executable, entry)
                assets.append(asset)
        else:
            asset = stage / f"{package_id}_{version}.tar.gz"
            write_archive(asset, directory, manifest)
            assets.append(asset)

        sums = stage / "SHA256SUMS"
        sums.write_text("".join(f"{sha256(asset)}  {asset.name}\n" for asset in assets), encoding="ascii")
        output.mkdir(exist_ok=False)
        for asset in [*assets, sums]:
            asset.rename(output / asset.name)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("tag", help="extension release tag such as web-access-v1.0.0")
    parser.add_argument("output", nargs="?", type=Path, help="new directory for the release assets")
    parser.add_argument("--check", action="store_true", help="validate the tag, manifests and checksums without building")
    args = parser.parse_args()
    if args.check == (args.output is not None):
        parser.error("provide either --check or an output directory")
    try:
        if args.check:
            check_tag(args.tag)
            print(f"Validated {args.tag}")
        else:
            build(args.tag, args.output)
    except (OSError, ValueError, KeyError, TypeError, subprocess.CalledProcessError) as error:
        parser.exit(1, f"build_release: {error}\n")
