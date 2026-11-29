# 发布扩展包

[扩展开发指南](../extensions.md) · [最小示例](quickstart.md)

## 生成归档和校验清单

从包的父目录生成发布文件。没有 `shasum` 时，可用 `sha256sum "$asset" > SHA256SUMS`。

```sh
asset=text-utils_1.0.0.tar.gz
tar -czf "$asset" -C text-utils package.json extensions
shasum -a 256 "$asset" > SHA256SUMS
```

归档根目录直接包含 `package.json` 和 `extensions/`，并保留入口的执行权限。`SHA256SUMS` 只包含当前归档的一条记录。

## 发布和安装

在扩展仓库创建公开 Release `text-utils-v1.0.0`，附上 `text-utils_1.0.0.tar.gz` 和 `SHA256SUMS`。

用户可以用固定版本直接安装。将 `OWNER` 和 `REPO` 换成扩展仓库的账号和仓库名。

```sh
pigo package install github:OWNER/REPO/text-utils@1.0.0
```
