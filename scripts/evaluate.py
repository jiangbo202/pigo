#!/usr/bin/env python3
"""Run the fixed repair evaluation against an installed Pigo candidate."""

import argparse
from collections import Counter
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import shutil
import statistics
import subprocess
import tempfile
import threading

from verify_candidate import check, config, no_go_env, runtime_target, unpack, verify_archives
from verify_reliability import run_reliability

DEEPSEEK_MODELS = ("deepseek/deepseek-flash", "deepseek-messages/deepseek-flash")
REPAIR_PROMPT = (
    "Read total_test.go and total.go using the tools. Use edit to change only the "
    "subtraction in Total to addition. Change no other file. Summarize after the edit."
)


class EvaluatorModel(BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        messages = request["messages"]
        last = messages[-1]
        edit = {"path": "total.go", "old_text": "first - second", "new_text": "first + second"}
        call = None
        text = "Fixture evaluation complete."
        if last["role"] == "user" and last["content"] == "fixture_permission":
            call = ("permission", "edit", edit)
        elif last["role"] == "user":
            call = ("read-test", "read", {"path": "total_test.go"})
        elif last["tool_call_id"] == "read-test":
            call = ("read-source", "read", {"path": "total.go"})
        elif last["tool_call_id"] == "read-source":
            call = ("edit", "edit", edit)
        elif last["tool_call_id"] == "permission":
            text = "Permission result was " + json.loads(last["content"])["status"]
        delta = {"content": text}
        stop = "stop"
        if call:
            identity, name, args = call
            delta = {"tool_calls": [{"index": 0, "id": identity, "type": "function",
                                     "function": {"name": name, "arguments": json.dumps(args)}}]}
            stop = "tool_calls"
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        for frame in ({"choices": [{"index": 0, "delta": delta}]},
                      {"choices": [{"index": 0, "finish_reason": stop}]},
                      {"choices": [], "usage": {"prompt_tokens": 10, "completion_tokens": 2, "total_tokens": 12}}):
            self.wfile.write(("data: " + json.dumps(frame) + "\n\n").encode())
        self.wfile.write(b"data: [DONE]\n\n")


def snapshot(root):
    return {path.relative_to(root).as_posix(): path.read_bytes() for path in root.rglob("*") if path.is_file()}


def evaluation(binary, fixture, agent, env, go, work, model, permission=False):
    work.mkdir()
    project = work / "project"
    shutil.copytree(fixture, project)
    before = snapshot(project)
    test_env = {name: value for name, value in os.environ.items() if not name.endswith("_API_KEY")}
    initial = subprocess.run([go, "test", "./..."], cwd=project, env=test_env, capture_output=True, timeout=100)
    check(initial.returncode != 0 and b"Total(7, 3) = 4, want 10" in initial.stdout, "evaluation fixture must start failing")
    diagnostic_path = work / "diagnostic.json"
    prompt = "fixture_permission" if permission else REPAIR_PROMPT
    cmd = [binary, "--agent-dir", agent, "--mode", "json", "--no-session", "--model", model,
           "--diagnostic-report", diagnostic_path, "-p", prompt]
    if not permission:
        cmd += ["--allow-write"]
    result = subprocess.run(cmd, cwd=project, env=env, capture_output=True, text=True, timeout=135)
    events = [json.loads(line) for line in result.stdout.splitlines()]
    diagnostic = json.loads(diagnostic_path.read_text())
    change = snapshot(project)
    paths = sorted(name for name in set(before) | set(change) if before.get(name) != change.get(name))
    expected_file = before["total.go"].replace(b"return first - second", b"return first + second", 1)
    expected_change = paths == ["total.go"] and change["total.go"] == expected_file
    tool_denied = any(e.get("tool", {}).get("status") == "denied" for e in events)
    completed = result.returncode == 0 and bool(events) and events[-1].get("status") == "succeeded"
    checks_passed = False
    if completed and expected_change:
        checks_passed = subprocess.run([go, "test", "./..."], cwd=project, env=test_env,
                                       capture_output=True, timeout=100).returncode == 0
    if not completed:
        classification = diagnostic.get("error_category", "run_failed")
    elif permission:
        classification = "passed" if tool_denied and not paths else "permission_mismatch"
    elif not expected_change:
        classification = "unexpected_diff"
    else:
        classification = "passed" if checks_passed else "test_failure"
    return {
        "scenario": "deny_write" if permission else "repair",
        "model": model,
        "classification": classification,
        "completed": completed,
        "changed_files": paths,
        "test_passed_after_edit": checks_passed,
        "permission_denied": tool_denied,
        **{key: diagnostic[key] for key in ("turns", "tools", "elapsed_ms", "input_tokens", "output_tokens", "total_tokens")},
    }


def aggregate(rows):
    groups = {}
    for row in rows:
        groups.setdefault((row["model"], row["scenario"]), []).append(row)
    result = []
    for (model, scenario), runs in groups.items():
        counts = Counter(run["classification"] for run in runs)
        durations = [run["elapsed_ms"] for run in runs]
        result.append({
            "model": model, "scenario": scenario, "attempts": len(runs),
            "passed": counts["passed"], "classifications": dict(counts),
            "median_ms": statistics.median(durations), "max_ms": max(durations),
            "mean_tool_calls": statistics.mean(run["tools"] for run in runs),
            "mean_total_tokens": statistics.mean(run["total_tokens"] for run in runs),
        })
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("dist", type=Path)
    parser.add_argument("--repeat", type=int, default=1)
    parser.add_argument("--live", action="store_true")
    parser.add_argument("--output", type=Path)
    opts = parser.parse_args()
    check(1 <= opts.repeat <= 5, "--repeat must be between 1 and 5")
    key = os.getenv("DEEPSEEK_API_KEY") if opts.live else None
    if opts.live:
        check(bool(key), "--live requires DEEPSEEK_API_KEY")
    go = shutil.which("go")
    check(go, "quality evaluation needs a separate Go toolchain")
    manifest = verify_archives(opts.dist)
    target = "_" + "_".join(str(x) for x in runtime_target()) + ".tar.gz"
    names = [name for name in manifest if name.endswith(target)]
    check(len(names) == 1, "no candidate for the evaluation platform")
    with tempfile.TemporaryDirectory(prefix="pigo-eval-") as tmp:
        directory = Path(tmp)
        bundle = unpack(opts.dist / names[0], directory)
        build = json.loads((bundle / "BUILDINFO.json").read_text())
        binary, fixture = bundle / "pigo", bundle / "testdata" / "repair"
        run_reliability(binary)
        agent = directory / "agent"
        env = no_go_env(directory, key)
        rows = []
        with ThreadingHTTPServer(("127.0.0.1", 0), EvaluatorModel) as server:
            thread = threading.Thread(target=server.serve_forever, daemon=True)
            thread.start()
            try:
                config(agent, server.server_port)
                rows.append(evaluation(binary, fixture, agent, env, go, directory / "permission",
                                       "fixture/local", permission=True))
                routes = ["fixture/local", *DEEPSEEK_MODELS] if opts.live else ["fixture/local"]
                for model in routes:
                    for _ in range(opts.repeat):
                        rows.append(evaluation(binary, fixture, agent, env, go, directory / f"run-{len(rows)}",
                                               model))
            finally:
                server.shutdown()
                thread.join()
        report = {"schema_version": 1, "candidate": build["version"], "commit": build["commit"],
                  "platform": list(runtime_target()), "fixture": "repair/Total", "reliability": "passed", "trials": rows,
                  "summary": aggregate(rows)}
        text = json.dumps(report, indent=2) + "\n"
        if opts.output:
            with opts.output.open("x", encoding="utf-8") as file:
                file.write(text)
        else:
            print(text, end="")
        check(all(row["classification"] == "passed" for row in rows), "evaluation has failed trials; review the report")


if __name__ == "__main__":
    main()
