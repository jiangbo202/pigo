#!/usr/bin/env python3
"""Close a macOS PTY during a tool call and verify cleanup and session resume."""

import argparse
import errno
import fcntl
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import pty
import select
import signal
import struct
import subprocess
import sys
import tempfile
import termios
from threading import Thread
import time

from verify_candidate import check, config, no_go_env


PID_FILE = "运行 进程.txt"
PROMPT = "在终端断开后恢复这条消息"
RESUME = "resume after the terminal disconnected"


class Model(BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def do_POST(self):
        messages = json.loads(self.rfile.read(int(self.headers["Content-Length"])))["messages"]
        if messages[-1]["content"] == RESUME:
            has_prompt = any(m["role"] == "user" and m["content"] == PROMPT for m in messages)
            delta, reason = {"content": "RESUMED" if has_prompt else "HISTORY_MISSING"}, "stop"
        else:
            command = f"sleep 60 & printf '%s %s\\n' \"$$\" \"$!\" > '{PID_FILE}'; wait"
            call = {"name": "bash", "arguments": json.dumps({"command": command})}
            delta = {"tool_calls": [{"index": 0, "id": "pty-bash", "type": "function", "function": call}]}
            reason = "tool_calls"
        frame = {"choices": [{"index": 0, "delta": delta, "finish_reason": reason}]}
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        self.wfile.write(f"data: {json.dumps(frame)}\n\ndata: [DONE]\n\n".encode())


def drain(master):
    if select.select([master], [], [], 0.05)[0]:
        try:
            return os.read(master, 65536)
        except OSError as exc:
            if exc.errno != errno.EIO:
                raise
    return b""


def wait_for(master, child, predicate, description):
    output = bytearray()
    deadline = time.monotonic() + 8
    while time.monotonic() < deadline and child.poll() is None:
        output.extend(drain(master))
        if predicate(output):
            return output
    raise RuntimeError(f"{description}. Recent terminal output: {bytes(output[-4000:])!r}")


def alive(pid):
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    return True


def run_case(binary, server, root, controlling_terminal, mode):
    work, agent = root / "工作 目录", root / "agent profile"
    work.mkdir()
    config(agent, server.server_port)
    env = no_go_env(root) | {"TERM": "xterm-256color", "NO_COLOR": "1"}
    (Path(env["PATH"]) / "sh").symlink_to("/bin/sh")
    (work / "编辑 器.sh").write_text("test -t 0 && test -t 1 && printf 'EDITOR_TTY_OK\\n'\n")
    env["EDITOR"] = "sh './编辑 器.sh'"
    base = [str(binary), "--agent-dir", str(agent)]
    settings = agent / "settings.json"
    settings.write_text(json.dumps(json.loads(settings.read_text()) | {"tuiMode": mode}))
    master, slave = pty.openpty()
    fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 28, 100, 0, 0))
    launch = base + ["--allow-bash"]
    if controlling_terminal:
        initialize = "import fcntl, os, sys, termios; fcntl.ioctl(0, termios.TIOCSCTTY, 0); os.execv(sys.argv[1], sys.argv[1:])"
        launch = [sys.executable, "-c", initialize, *launch]
    child = None
    shell_pids = []
    pid_file = work / PID_FILE
    try:
        child = subprocess.Popen(launch, cwd=work, env=env, stdin=slave, stdout=slave, stderr=slave, start_new_session=True)
        os.close(slave)
        slave = None
        output = wait_for(master, child, lambda output: b"Type a message" in output, "Pigo prompt did not open")
        check((b"\x1b[?1049h" in output) == (mode == "fullscreen"), "unexpected terminal mode")
        os.write(master, b"\x07")
        wait_for(master, child, lambda output: b"EDITOR_TTY_OK" in output and b"Draft updated" in output,
                 "Ctrl+G did not give the editor a terminal and return to Pigo")
        os.write(master, (PROMPT + "\r").encode())
        wait_for(master, child, lambda _: pid_file.exists() and pid_file.read_text().endswith("\n"), "Bash did not start")
        shell_pids = [int(pid) for pid in pid_file.read_text().split()]
        check(len(shell_pids) == 2 and all(map(alive, shell_pids)), "the Bash fixture was not running before hangup")
        os.close(master)
        master = None
        code = child.wait(timeout=8)
        deadline = time.monotonic() + 3
        while any(map(alive, shell_pids)) and time.monotonic() < deadline:
            time.sleep(0.02)
        check(code == 130 and not any(map(alive, shell_pids)),
              f"PTY disconnect exited with {code}, surviving commands: {[pid for pid in shell_pids if alive(pid)]}")

        [journal] = list((agent / "sessions").rglob("*.jsonl"))
        records = [json.loads(line) for line in journal.read_text().splitlines()]
        outcomes = [r for r in records if r.get("type") == "tool_result"]
        check(len(outcomes) == 1 and outcomes[0]["outcome"]["status"] == "interrupted", "Bash interruption was not saved")
        check(records[-1].get("type") == "run_end" and records[-1]["value"] == "canceled", "the session did not save a canceled run")
        resumed = subprocess.run(base + ["--resume", records[0]["session_id"], "-p", RESUME],
                                 cwd=work, env=env, text=True, capture_output=True, timeout=10)
        check(resumed.returncode == 0 and "RESUMED" in resumed.stdout, "Pigo did not resume the saved conversation")
        check([int(pid) for pid in pid_file.read_text().split()] == shell_pids, "resume replayed Bash")
    finally:
        for fd in (master, slave):
            if fd is not None:
                os.close(fd)
        if child is not None and child.poll() is None:
            child.kill()
            child.wait()
        if pid_file.exists() and not shell_pids:
            shell_pids = [int(pid) for pid in pid_file.read_text().split()]
        if any(map(alive, shell_pids)):
            for pid in shell_pids:
                try:
                    os.kill(pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass


def run_disconnect(binary):
    check(sys.platform == "darwin", "this PTY acceptance test requires macOS")
    with tempfile.TemporaryDirectory(prefix="pigo-pty-") as scratch, ThreadingHTTPServer(("127.0.0.1", 0), Model) as server:
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            for controlling_terminal, mode in ((True, "fullscreen"), (False, "regular")):
                root = Path(scratch) / mode
                root.mkdir()
                run_case(binary.resolve(), server, root, controlling_terminal, mode)
                print(f"Verified {mode} PTY disconnect, Bash process cleanup, and session resume.")
        finally:
            server.shutdown()
            thread.join()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    run_disconnect(parser.parse_args().binary)
