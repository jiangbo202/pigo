# 安装 Pigo

[English](install.en.md) · [文档索引](README.md)

预编译包适用于 macOS Apple Silicon 和 Linux x86-64，无需安装 Go。已有 Go 环境时也可直接从源码安装。

## 下载预编译包（无需 Go）

从已发布版本的 **Assets** 下载对应平台的 `.tar.gz` 和同一版本的 `SHA256SUMS`。 [GitHub Releases](https://github.com/jiangbo202/pigo/releases)

| 平台 | 压缩包后缀 |
| --- | --- |
| macOS（Apple Silicon） | `_darwin_arm64.tar.gz` |
| Linux（x86-64） | `_linux_amd64.tar.gz` |

在下载目录打开终端，把第一行替换成你下载的文件名。下面的命令会校验、解压并安装到个人目录，无需 `sudo`。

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

把 `~/.local/bin` 加入 `PATH` 后，可以在任意项目目录运行 `pigo`。也可以直接运行 `~/.local/bin/pigo`。

<a id="go-install"></a>

## 使用 Go（可选）

已有 Go 1.27.4 或更新版本时，可以运行 `go install github.com/jiangbo202/pigo/cmd/pigo@latest`。从源码构建可在仓库根目录运行 `go build -o ./pigo ./cmd/pigo`。

## 更新 Pigo

支持自更新的 Pigo 可以通过 Go 更新本体。运行时需要在 `PATH` 中能找到 `go`，并有权限写入当前 Pigo 可执行文件所在的目录。

```sh
pigo update         # 更新到最新正式标签
pigo update --main  # 更新到 GitHub main 分支
pigo --version
```

Pigo 先构建并校验候选版本，再替换当前运行的二进制。`update` 会跳过相同或更旧的版本。配置、会话和扩展保留在原目录。

如果已安装的版本还没有 `update` 命令，可以先用 `go install github.com/jiangbo202/pigo/cmd/pigo@main` 安装包含该命令的主分支版本。

[安装后开始使用](../README.md#快速开始)
