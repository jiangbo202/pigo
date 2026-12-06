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

在 `pigo-extensions` 仓库提交发布改动前，可先执行版本和校验值检查。发布工作流在构建产物前也会执行这项检查。

```sh
python3 scripts/build_release.py pigo-memory-v1.0.0 --check
```

标签必须符合 `PACKAGE-vVERSION`，并指向包含对应 `package.json` 版本的提交。Go 扩展的 `extension.json` 也要使用相同版本。若旧发布任务因版本不一致失败，修正版本与标签指向后，推送对应标签触发新的任务。GitHub Actions 重跑会沿用原任务的提交。 [GitHub Actions 重跑说明](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/re-run-workflows-and-jobs)

在扩展仓库创建公开 Release `text-utils-v1.0.0`，附上 `text-utils_1.0.0.tar.gz` 和 `SHA256SUMS`。

用户可以用固定版本直接安装。将 `OWNER` 和 `REPO` 换成扩展仓库的账号和仓库名。

```sh
pigo package install github:OWNER/REPO/text-utils@1.0.0
```
