# Pigo Extensions

[简体中文](README.md) · English

Install, enable, and upgrade Pigo extension packages independently. Each package owns its version in `package.json` and keeps its README and changelog in its package directory. [Pigo project](https://github.com/jiangbo202/pigo) · [Pigo installation guide](https://github.com/jiangbo202/pigo/blob/main/docs/install.en.md)

| Package | What it provides | Documentation |
| --- | --- | --- |
| Web Access | Search public web pages and return sources. | [Install and use](web-access/README.md) · [Changelog](web-access/CHANGELOG.md) |
| Project Checks | Find project check commands, reproduce failures, and report results. | [Install and use](project-checks/README.md) · [Changelog](project-checks/CHANGELOG.md) |
| MCP Adapter | Discover and call allowed MCP tools on demand. | [Install and use](mcp-adapter/README.md) · [Changelog](mcp-adapter/CHANGELOG.md) |
| Subagents | Delegate read-only tasks and run parallel, sequential, and background workflows. | [Install and verify](subagents/README.md) · [Changelog](subagents/CHANGELOG.md) · [Pi compatibility](subagents/COMPATIBILITY.md) |
| Pigo Memory | Save and retrieve project notes with sources. | [Build and use](pigo-memory/README.md) · [Changelog](pigo-memory/CHANGELOG.md) |
| Pigo Compose | Inspect local Compose status, bounded redacted logs, configuration, and network topology. | [Build and use](pigo-compose/README.md) · [Changelog](pigo-compose/CHANGELOG.md) |
| Pigo Kube | Diagnose Kubernetes rollouts, Flux reconciliation, and Collector span forwarding, or preview a rollout locally in kind. | [Build and use](pigo-kube/README.md) · [Changelog](pigo-kube/CHANGELOG.md) |

## Installing and managing packages

See each package's README for its install commands, runtime requirements, and examples. Pigo installs at user scope and enables the installed version by default. For packages that support project installation, use `--local` in a trusted project. Use an absolute path when installing a local package from a different working directory.

Each package is optional. Subagents background jobs run in the extension worker. A compatible Pigo host provides the shared `/extension-tasks` panel and session notifications.

Run `pigo package list` to see installed versions or `pigo package disable ID` to deactivate a package. To verify a clean installation, create a directory with `test_dir="$(mktemp -d)"` and use `pigo --agent-dir "$test_dir"` for installation and trial commands.

## Building and releasing

Update the package's `package.json`, its executable `extension.json` if present, and its changelog when cutting a release. Keep its README installation examples current. Release each package on its own version schedule.

The `files` object in `package.json` records SHA-256 digests for bundled files, including the package README and changelog. Refresh the digests when those files change. The build script requires Python 3.11 or later. Building Go extensions also requires Go 1.25 or later. Use a new output directory.

```sh
python3 scripts/build_release.py mcp-adapter-v1.0.0 --check
python3 scripts/build_release.py mcp-adapter-v1.0.0 dist/mcp-adapter-1.0.0
(cd dist/mcp-adapter-1.0.0 && shasum -a 256 -c SHA256SUMS)
bash scripts/smoke_packages.sh ../pigo/pigo
```

For a local install, extract the archive matching the Pigo executable into an empty directory and pass that directory to `pigo package install`. Executable extensions use platform archives named `PACKAGE_VERSION_GOOS_GOARCH.tar.gz`. Project Checks uses a universal `PACKAGE_VERSION.tar.gz` archive.

Pushes to `main`, pull requests and manual [CI runs](.github/workflows/ci.yml) check all packages on Linux against both Pigo main and the latest stable Pigo. Executable extensions ship x86-64 and ARM64 archives for macOS and Linux. Project Checks uses a single universal archive.

Push a `PACKAGE-vVERSION` tag matching the manifest. The [release workflow](.github/workflows/release.yml) checks the complete archive set, SHA-256 digests, bundled manifests, files and binary architectures. Linux installation with stable Pigo must pass before publication. The workflow uploads the archives and `SHA256SUMS`, downloads all assets and compares them byte for byte. The macOS installation check runs independently and cannot block publication. Reruns compare existing releases without replacing files.

To test downloaded assets, check out the matching tag, place all archives and `SHA256SUMS` in a dedicated directory and run `bash scripts/smoke_release.sh PACKAGE-vVERSION /path/to/assets /path/to/pigo`. [Pigo extension development guide](https://github.com/jiangbo202/pigo/blob/main/docs/extensions.md)

Run `--check` before tagging. It verifies the version and bundled file checksums, plus the extension manifest version and executable entry for Go packages. The release workflow runs the same check before compilation.

This repository is licensed under the MIT License. [LICENSE](LICENSE)
