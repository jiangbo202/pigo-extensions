# Pigo Extensions

[简体中文](README.md) · English

This is Pigo's separate extension package repository. The Pigo project provides the `pigo` command, the model and session runtime, and the extension loader. This repository distributes tools, skills, and templates that you can install, enable, and upgrade independently with the Pigo CLI. [Pigo project](https://github.com/jiangbo202/pigo) · [Pigo installation guide](https://github.com/jiangbo202/pigo/blob/main/docs/install.en.md)

## Packages

| Package | What it provides |
| --- | --- |
| [Web Access](web-access/package.json) | Public web search for Pigo, with source titles, links, and excerpts. |
| [Project Checks](project-checks/package.json) | A project-checking skill and report template for finding test commands, reproducing failures, and reporting results. |

## Web Access runtime requirements

This repository contains the Go source for Web Access. When publishing `web-access@1.0.0`, GitHub Actions builds the `search` executable and includes it in the platform-specific `.tar.gz` archives on GitHub Releases. The archives cover macOS and Linux on x86-64 and ARM64. Installing them with Pigo requires neither Python nor Go.

Searching requires access to Exa’s hosted MCP service. Exa receives the search query and objective. An Exa API key is optional.

Use a Pigo build that supports platform-specific packages. The installer selects the archive for the **Pigo executable’s** operating system and architecture. For example, an x86-64 Pigo build running on Apple Silicon selects `darwin_amd64`. If Pigo reports `no package for`, check the release’s `SHA256SUMS` and platform archives.

Python 3.11+ and Go 1.25+ are required to build the release archives from source.

## Installation

Install Pigo and run `pigo package --help` to confirm that package management is available. Once the public GitHub Releases are available, replace `OWNER/REPO` with the repository that publishes these packages.

```sh
repo='OWNER/REPO'
pigo package install "github:$repo/web-access@1.0.0"
pigo package install "github:$repo/project-checks@1.0.0"
pigo package list
```

You can also install Project Checks directly from this repository’s root.

```sh
pigo package install ./project-checks
```

Pigo installs to your user scope, activates the installed version, and authorizes its executable tools by default. To install for a trusted project, run the install command from that project and add `--local`. If you install from source in that case, use the package directory’s absolute path. Run `pigo package list` to check the status or `pigo package disable web-access` to turn off web search.

To verify a clean installation, create a temporary directory with `test_dir="$(mktemp -d)"` and use `pigo --agent-dir "$test_dir"` for the install, verification, and trial commands. Your existing settings, sessions, and packages stay in their original directory.

## Usage

- To try **Web Access**, ask Pigo “Find the latest stable Go release and cite go.dev.”
- **Project Checks** provides a skill and report template. In Pigo, try `/skill:project-checks Find this project's tests and reproduce any failures`. Pigo uses the skill to find the project's existing commands and runs them according to its tool permissions and approval settings.

After installing Project Checks, you can render the report template offline with sample data.

```sh
pigo --template project-check-report \
  --template-args '{"target":"Example project","results":"go test ./... passed"}' --preview-template
```

## Building and publishing

Each package’s `package.json` records its version and the SHA-256 digest of each bundled static file. Update the manifest when you add or change a bundled static file. The build script requires Python 3.11 or later. Building Web Access also requires Go 1.25 or later. The output directory must be new.

```sh
python3 scripts/build_release.py web-access-v1.0.0 dist/web-access-1.0.0
(cd dist/web-access-1.0.0 && shasum -a 256 -c SHA256SUMS)
```

For local installation, select the archive that matches your Pigo binary. This example uses Apple Silicon.

```sh
mkdir -p dist/web-access-local
tar -xzf dist/web-access-1.0.0/web-access_1.0.0_darwin_arm64.tar.gz -C dist/web-access-local
pigo package install ./dist/web-access-local
```

Pull requests run Web Access unit tests with the race detector, build both candidate packages, and use Pigo's `main` branch to verify installation, resource discovery, template rendering, and the extension handshake. Run the same offline package checks with a local Pigo binary.

```sh
bash scripts/smoke_packages.sh ../pigo/pigo
```

Push a `PACKAGE-vVERSION` tag matching the manifest, such as `web-access-v1.0.0` or `project-checks-v1.0.0`. The workflow creates a GitHub Release with the same name and uploads the archives and `SHA256SUMS`. Web Access publishes one `PACKAGE_VERSION_GOOS_GOARCH.tar.gz` per platform, with the binary’s SHA-256 recorded in the generated package manifest. Project Checks uses the universal archive `PACKAGE_VERSION.tar.gz`. [Pull request checks](.github/workflows/ci.yml) · [Release workflow](.github/workflows/release.yml) · [Pigo extension development guide](https://github.com/jiangbo202/pigo/blob/main/docs/extensions.md)

This repository is licensed under the MIT License. [LICENSE](LICENSE)
