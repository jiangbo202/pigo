#!/usr/bin/env python3
"""Exercise the shipped binary across an interrupted edit, resume and undo."""

import argparse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
from pathlib import Path
import shutil
import subprocess
import tempfile
from threading import Event, Thread

from verify_candidate import check, config, no_go_env


FILE = "测试 文件.txt"
BEFORE = "用户已有的未提交改动\nbefore\n"
AFTER = "用户已有的未提交改动\nafter\n"


class Model(BaseHTTPRequestHandler):
    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        messages = request["messages"]
        last = messages[-1]
        if last["role"] == "tool":
            if json.loads(last["content"])["status"] == "ok":
                self.server.edit_finished.set()
                self.server.release_request.wait(12)
                return
            return self.reply({"content": "write denied"})
        if last["content"] == "resume without another edit":
            has_result = any(item["role"] == "tool" and "saved" in item["content"] for item in messages)
            return self.reply({"content": "recover result" if has_result else "missing result"})
        self.server.edit_requests += 1
        call = {"path": FILE, "old_text": "before", "new_text": "after"}
        self.reply({"tool_calls": [{"index": 0, "id": "fixture-edit", "type": "function",
                                    "function": {"name": "edit", "arguments": json.dumps(call)}}]}, "tool_calls")

    def reply(self, delta, reason="stop"):
        frame = {"choices": [{"index": 0, "delta": delta, "finish_reason": reason}]}
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        self.wfile.write(f"data: {json.dumps(frame)}\n\ndata: [DONE]\n\n".encode())

    def log_message(self, _format, *args):
        pass


def run_reliability(binary):
    binary = Path(binary).resolve()
    with tempfile.TemporaryDirectory(prefix="pigo-reliability-") as scratch, ThreadingHTTPServer(("127.0.0.1", 0), Model) as server:
        root = Path(scratch)
        work, agent = root / "含 中文路径", root / "agent profile"
        work.mkdir()
        target = work / FILE
        server.edit_finished, server.release_request = Event(), Event()
        server.edit_requests = 0
        config(agent, server.server_port)
        env = no_go_env(root)
        git = shutil.which("git")
        check(git is not None, "reliability verification requires Git to create a dirty-worktree fixture")
        git_base = [git, "-C", str(work), "-c", "core.hooksPath=/dev/null"]
        target.write_text("before\n", encoding="utf-8")
        subprocess.run(git_base + ["init", "--quiet"], env=env, check=True, timeout=5)
        subprocess.run(git_base + ["add", "--", FILE], env=env, check=True, timeout=5)
        subprocess.run(git_base + ["-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
                                   "commit", "--quiet", "-m", "baseline"], env=env, check=True, timeout=5)
        target.write_text(BEFORE, encoding="utf-8")
        original_git_diff = subprocess.check_output(git_base + ["diff", "--", FILE], env=env, timeout=5)
        check(bool(original_git_diff), "fixture should have user modifications before the agent runs")
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()
        base = [str(binary), "--agent-dir", str(agent)]

        def run(*args, success=True):
            result = subprocess.run(base + list(args), cwd=work, env=env, text=True,
                                    capture_output=True, timeout=20)
            check((result.returncode == 0) == success, f"{args}: {result.stdout} {result.stderr}")
            return result.stdout, result.stderr

        try:
            with subprocess.Popen(base + ["--mode", "json", "--permissions", "review", "--allow-write", "-p", "edit once"],
                                  cwd=work, env=env, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE) as child:
                try:
                    check(server.edit_finished.wait(10), "candidate did not durably finish the first edit")
                finally:
                    child.kill()
                    child.wait(timeout=5)
                    server.release_request.set()
            check(target.read_text() == AFTER, "interrupted run changed unrelated contents")
            session_list, _ = run("session", "list")
            session_id = session_list.split()[0]
            restored, _ = run("--resume", session_id, "-p", "resume without another edit")
            check("recover result" in restored and server.edit_requests == 1, "resume lost or repeated the edit")
            listing, _ = run("session", "changes", session_id)
            change_id, status, _, run_id, filename = listing.strip().split("\t")
            check(status == "applied" and bool(run_id) and filename == FILE, "recorded edit is missing")
            diff, _ = run("session", "changes", session_id, change_id)
            check("-before" in diff and "+after" in diff, "unexpected change preview")
            target.write_text(AFTER + "subsequent user edit\n", encoding="utf-8")
            run("session", "undo", session_id, change_id, "--apply", success=False)
            check(target.read_text().endswith("subsequent user edit\n"), "undo touched a later edit")
            target.write_text(AFTER, encoding="utf-8")
            run("session", "undo", session_id, change_id, "--apply")
            check(target.read_text() == BEFORE, "undo did not preserve the earlier user changes")
            check(subprocess.check_output(git_base + ["diff", "--", FILE], env=env, timeout=5) == original_git_diff,
                  "undo changed the original worktree diff")
            output, _ = run("--permissions", "read-only", "--no-session", "-p", "try editing")
            check("write denied" in output and target.read_text() == BEFORE, "read-only allowed a modification")
            report, _ = run("doctor", "--json")
            check(any(item["name"] == "model" and item["status"] == "ok" for item in json.loads(report)["checks"]),
                  "doctor did not identify configured credentials")
            check(env["BETA_FIXTURE_KEY"] not in report, "doctor exposed a credential")
        finally:
            server.release_request.set()
            server.shutdown()
            thread.join()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    run_reliability(parser.parse_args().binary)
    print("Verified interrupted edit, session resume, guarded undo, read-only policy, and offline doctor.")
