# Install Pigo

[简体中文](install.md) · [English README](README.en.md)

Prebuilt binaries are available for macOS on Apple Silicon and Linux on x86-64 once a Release is published. You can also install from source with Go.

## Download a prebuilt binary (no Go required)

Open a published release and download the `.tar.gz` for your platform and the `SHA256SUMS` file from the same release's **Assets**. [GitHub Releases](https://github.com/jiangbo202/pigo/releases)

| Platform | Archive suffix |
| --- | --- |
| macOS (Apple Silicon) | `_darwin_arm64.tar.gz` |
| Linux (x86-64) | `_linux_amd64.tar.gz` |

Open a terminal in the download directory and replace the filename on the first line with the one you downloaded. These commands verify and extract the archive, then install Pigo in your user directory without `sudo`.

```sh
archive=pigo_vX.Y.Z_darwin_arm64.tar.gz
(
  set -e
  if command -v sha256sum >/dev/null 2>&1; then
    grep -F "  $archive" SHA256SUMS | sha256sum -c
  else
    grep -F "  $archive" SHA256SUMS | shasum -a 256 -c
  fi
  tar -xzf "$archive"
  mkdir -p "$HOME/.local/bin"
  install -m 755 "${archive%.tar.gz}/pigo" "$HOME/.local/bin/pigo"
  "$HOME/.local/bin/pigo" --version
)
```

Add `~/.local/bin` to `PATH` to run `pigo` from any project directory, or run `~/.local/bin/pigo` directly.

<a id="go-install"></a>

## Install with Go (optional)

If you already have Go 1.27.4 or later, run `go install github.com/jiangbo202/pigo/cmd/pigo@latest`. To build from source, run `go build -o ./pigo ./cmd/pigo` at the repository root.

## Update Pigo

Self-updating requires `go` on your `PATH` and write access to the directory containing the current Pigo executable.

```sh
pigo update         # Update to the latest stable tag
pigo update --main  # Update from the GitHub main branch
pigo --version
```

Pigo builds and verifies the candidate before replacing the current executable. It skips identical and older versions. Your settings, sessions, and extensions stay in their original directories.

If your installed version predates the `update` command, install a main-branch build that includes it with `go install github.com/jiangbo202/pigo/cmd/pigo@main`.

[Get started after installing](README.en.md#quick-start)
