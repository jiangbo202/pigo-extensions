"""Verify the complete release set, including every packaged file and binary target."""

import argparse
import hashlib
import json
from pathlib import Path
import platform
import tarfile

from build_release import GO_ENTRIES, GO_TARGETS, check_tag, sha256


def require(condition, message):
    if not condition:
        raise ValueError(message)


def binary_target(data):
    if data.startswith(b"\x7fELF\x02\x01"):
        return {62: "linux_amd64", 183: "linux_arm64"}.get(int.from_bytes(data[18:20], "little"))
    if data.startswith(b"\xcf\xfa\xed\xfe"):
        return {0x1000007: "darwin_amd64", 0x100000C: "darwin_arm64"}.get(int.from_bytes(data[4:8], "little"))
    return None


def verify(tag, assets):
    package, version, _, manifest = check_tag(tag)
    entry = GO_ENTRIES.get(package)
    targets = GO_TARGETS if entry else ("",)
    archives = {assets / f"{package}_{version}{'_' + t if t else ''}.tar.gz": t for t in targets}
    sums = assets / "SHA256SUMS"
    require(set(assets.iterdir()) == {*archives, sums}, "missing or unexpected release asset")
    expected = "".join(f"{sha256(path)}  {path.name}\n" for path in archives)
    require(sums.read_bytes() == expected.encode("ascii"), "invalid SHA256SUMS")
    for path, target in archives.items():
        with tarfile.open(path, "r:gz") as bundle:
            files = dict(manifest["files"])
            if entry:
                files[entry] = None
            members = bundle.getmembers()
            require(all(m.isfile() for m in members) and
                    sorted(m.name for m in members) == sorted(["package.json", *files]),
                    f"{path.name}: unexpected archive contents")
            for name, digest in files.items():
                with bundle.extractfile(name) as source:
                    actual = hashlib.file_digest(source, "sha256").hexdigest()
                if name == entry:
                    with bundle.extractfile(name) as source:
                        require(binary_target(source.read(32)) == target, f"{path.name}: wrong binary target")
                    require(bundle.getmember(name).mode & 0o111, f"{path.name}: missing executable bit")
                    files[name] = actual
                else:
                    require(actual == digest.lower(), f"{path.name}: checksum mismatch for {name}")
            with bundle.extractfile("package.json") as source:
                require(json.load(source) == {**manifest, "files": files}, f"{path.name}: wrong manifest")
        print(f"Verified {path.name}")
    return archives


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("tag")
    parser.add_argument("assets", type=Path)
    parser.add_argument("--extract", type=Path, help="extract the verified native package for installation")
    args = parser.parse_args()
    archives = verify(args.tag, args.assets)
    if args.extract:
        arch = {"x86_64": "amd64", "aarch64": "arm64", "arm64": "arm64"}[platform.machine()]
        native = f"{platform.system().lower()}_{arch}"
        path, = (p for p, target in archives.items() if target in ("", native))
        args.extract.mkdir()
        with tarfile.open(path, "r:gz") as bundle:
            bundle.extractall(args.extract, filter="data")
