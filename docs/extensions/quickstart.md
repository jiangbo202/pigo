# 开发第一个扩展

[扩展开发指南](../extensions.md) · [协议 v1](protocol-v1.md) · [发布扩展](publishing.md)

## 创建一个扩展包

下面创建 `text-utils@1.0.0`，提供一个统计字符数的工具。`package.json` 是包清单，`extension.json` 是扩展清单。包可以包含多个扩展，扩展 ID 要与所在目录名一致。

```text
text-utils/
├── package.json
└── extensions/
    └── text-utils/
        ├── extension.json
        └── count-text
```

将以下内容保存为 `text-utils/extensions/text-utils/extension.json`。

```json
{
  "id": "text-utils",
  "version": "1.0.0",
  "protocolMin": 1,
  "protocolMax": 1,
  "entry": "count-text",
  "tools": [
    {
      "name": "count_text",
      "description": "Count characters in the supplied text.",
      "permission": "read",
      "fields": [
        { "name": "text", "type": "string", "required": true, "max": 2048 }
      ]
    }
  ]
}
```

`entry` 相对于扩展清单所在目录。可用的权限和参数类型见 [协议 v1](protocol-v1.md#工具清单)。

将下面的入口程序保存为 `text-utils/extensions/text-utils/count-text`。示例需要系统的 `/usr/bin:/bin` 中有 Python 3。

```python
#!/usr/bin/env python3
import json
import sys

for line in sys.stdin:
    request = json.loads(line)
    method = request["method"]
    if method in {"cancel", "shutdown"}:
        break

    reply = {"id": request["id"]}
    params = request.get("params", {})
    if method == "initialize" and params.get("protocol_version") == 1:
        reply["result"] = {"protocol_version": 1, "extension_id": "text-utils"}
    elif method == "tool/call" and params.get("name") == "count_text":
        text = params["arguments"]["text"]
        reply["result"] = {"status": "ok", "output": f"{len(text)} characters"}
    else:
        reply["error"] = {"code": "unsupported_request"}

    print(json.dumps(reply), flush=True)
```

给入口添加执行权限，并在 `text-utils/` 的父目录生成包清单。清单要列出包内除 `package.json` 外的全部文件及其 SHA-256。修改文件后重新生成哈希，发布更新时提高包版本。

```sh
chmod +x text-utils/extensions/text-utils/count-text
python3 - <<'PY'
import hashlib
import json
from pathlib import Path

root = Path('text-utils')
files = {
    path.relative_to(root).as_posix(): hashlib.sha256(path.read_bytes()).hexdigest()
    for path in sorted((root / 'extensions').rglob('*')) if path.is_file()
}
manifest = {'id': 'text-utils', 'version': '1.0.0', 'files': files}
(root / 'package.json').write_text(json.dumps(manifest, indent=2) + '\n', encoding='utf-8')
PY
```

## 本地安装和验证

从包的父目录执行以下命令。临时配置目录可以隔离开发测试和日常使用。

```sh
agent_dir="$(mktemp -d)"
pigo --agent-dir "$agent_dir" package install ./text-utils
pigo --agent-dir "$agent_dir" package list
pigo --agent-dir "$agent_dir" --resources
```

安装默认启用该版本，资源列表应出现 `extensions` 和 `text-utils`。实际调用需要能使用工具的模型。用同一个配置目录启动 Pigo，选择模型后输入「用 `text-utils__count_text` 统计 `Pigo` 的字符数」，预期工具输出 `4 characters`。用 `--enable=false` 可以先安装、稍后启用。
