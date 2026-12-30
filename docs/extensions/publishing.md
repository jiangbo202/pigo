# 发布扩展包

[扩展开发指南](../extensions.md) · [最小示例](quickstart.md)

## 生成归档和校验清单

从包的父目录生成发布文件。没有 `shasum` 时，可用 `sha256sum "$asset" > SHA256SUMS`。

```sh
asset=text-utils_1.0.0.tar.gz
tar -czf "$asset" -C text-utils package.json extensions
shasum -a 256 "$asset" > SHA256SUMS
```

归档根目录直接包含 `package.json` 和 `extensions/`，并保留入口的执行权限。通用归档在 `SHA256SUMS` 中对应一条记录。

发布预编译扩展时，可按 `ID_VERSION_GOOS_GOARCH.tar.gz` 命名，例如 `text-utils_1.0.0_darwin_arm64.tar.gz`。将所有归档的 SHA-256 写入同一个 `SHA256SUMS`，每个归档一行。每份归档的 `package.json` 都须记录该归档内二进制的 SHA-256。Pigo 优先选择与自身系统和架构匹配的归档，没有匹配项时选择通用归档。

扩展文档应列清楚构建依赖和用户机器上的运行依赖。以 Web Access 为例，打包时使用 Python 和 Go，用户安装的归档已包含可执行文件。若扩展入口是脚本，还应注明运行时所需的解释器和路径。

## 发布和安装

### 发布 pigo-extensions 中的包

在 [pigo-extensions](https://github.com/jiangbo202/pigo-extensions) 仓库根目录运行检查。以已发布的 Web Access 和 Project Checks 为例，以下命令只检查标签、版本和随包文件校验值，不会创建标签或发布版本。

```sh
python3 scripts/build_release.py web-access-v1.0.1 --check
python3 scripts/build_release.py project-checks-v1.0.1 --check
```

发布新版本时，更新包的 README、CHANGELOG、`package.json` 版本和文件摘要。可执行扩展还需同步 `extension.json` 的版本。用新版本运行上述检查，提交并通过 CI 后，在该提交上推送 `PACKAGE-vVERSION` 标签。已发布的版本需要修正时，请使用新版本号。

[发布工作流](https://github.com/jiangbo202/pigo-extensions/blob/main/.github/workflows/release.yml) 会构建归档并校验包内文件。Linux 安装验证通过后，工作流创建 GitHub Release、上传归档和 `SHA256SUMS`，再重新下载比对。macOS 安装验证独立运行，排队或失败不阻塞发布。

### 从自己的仓库发布示例包

在自己的公开仓库中为[最小示例](quickstart.md)创建 `text-utils-v1.0.0` Release，附上前面生成的 `text-utils_1.0.0.tar.gz` 和 `SHA256SUMS`。发布后，将下方的 `OWNER` 和 `REPO` 换成该仓库的账号和名称。

```sh
pigo package install github:OWNER/REPO/text-utils@1.0.0
```
