#!/usr/bin/env python3
"""Install and exercise a Pigo beta archive with no Go on the runtime PATH."""

import argparse
import hashlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path, PurePosixPath
import platform
import re
import selectors
import shutil
import subprocess
import tarfile
import tempfile
import threading
import time


def check(condition, description):
    if not condition:
        raise RuntimeError(description)


def runtime_target():
    arch = {"aarch64": "arm64", "arm64": "arm64", "x86_64": "amd64", "amd64": "amd64"}
    return platform.system().lower(), arch.get(platform.machine().lower())


def verify_archives(dist):
    manifest = {}
    versions = set()
    for line in (dist / "SHA256SUMS").read_text().splitlines():
        match = re.fullmatch(r"([0-9a-f]{64})  (pigo_(v[0-9]+\.[0-9]+\.[0-9]+(?:-(?:beta|rc)\.[0-9]+)?)_(?:darwin_arm64|linux_amd64)\.tar\.gz)", line)
        check(match is not None, "invalid checksum record")
        expected, name, version = match.groups()
        versions.add(version)
        check(name not in manifest, "duplicate archive in checksum manifest")
        with (dist / name).open("rb") as archive:
            digest = hashlib.sha256()
            for chunk in iter(lambda: archive.read(1 << 20), b""):
                digest.update(chunk)
        check(digest.hexdigest() == expected, f"checksum mismatch for {name}")
        manifest[name] = expected
    check(len(manifest) == 2 and len(versions) == 1, "both archives of one candidate are required")
    return manifest


def unpack(archive, directory):
    base = archive.name.removesuffix(".tar.gz")
    seen = set()
    size = 0
    with tarfile.open(archive, "r:gz") as bundle:
        for item in bundle:
            path = PurePosixPath(item.name)
            check(item.isfile() and len(path.parts) >= 2 and path.parts[0] == base
                  and not any(part.startswith(".") for part in path.parts), "unexpected archive member")
            check(path not in seen, "duplicate archive member")
            seen.add(path)
            size += item.size
            check(len(seen) <= 128 and size <= 100 << 20, "archive exceeds candidate limits")
            dest = directory.joinpath(*path.parts)
            dest.parent.mkdir(parents=True, exist_ok=True)
            with bundle.extractfile(item) as source, dest.open("xb") as target:
                shutil.copyfileobj(source, target)
            dest.chmod(item.mode & 0o755)
    return directory / base


def no_go_env(directory, key=None):
    allowed = directory / "runtime-path"
    allowed.mkdir()
    hosts = ["/usr/bin", "/bin", "/usr/local/bin", "/opt/homebrew/bin"]
    for name in ("cat", "ls", "printf", "python3", "sleep"):
        executable = shutil.which(name, path=os.pathsep.join(hosts))
        if executable:
            # The extension protocol intentionally uses its own minimal PATH.
            (allowed / name).symlink_to(executable)
    home = directory / "home"
    home.mkdir()
    env = {"PATH": str(allowed), "HOME": str(home), "LANG": "C.UTF-8",
           "BETA_FIXTURE_KEY": "offline-placeholder"}
    if key:
        env["DEEPSEEK_API_KEY"] = key
        for name in ("HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "SSL_CERT_FILE", "SSL_CERT_DIR"):
            if name in os.environ:
                env[name] = os.environ[name]
    check(shutil.which("go", path=env["PATH"]) is None, "runtime PATH unexpectedly contains Go")
    return env


class FixtureModel(BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        messages = request["messages"]
        last = messages[-1]
        text = "BETA_ANSWER"
        call = None
        if last["role"] == "tool":
            result = json.loads(last["content"])
            text = "BETA_READ_OK" if "beta fixture" in result["output"] else "BETA_EDIT_" + result["status"].upper()
        elif last["content"] == "fixture_read":
            call = ("read", {"path": "note.txt"})
        elif last["content"] == "fixture_edit":
            call = ("edit", {"path": "note.txt", "old_text": "before", "new_text": "after"})
        elif last["content"] == "resume_anchor":
            text = "BETA_RESUMED" if any("remember anchor" in (msg.get("content") or "") for msg in messages) else "BETA_CONTEXT_MISSING"
        delta = {"content": text}
        stop = "stop"
        if call:
            name, args = call
            delta = {"tool_calls": [{"index": 0, "id": "fixture-tool", "type": "function",
                                     "function": {"name": name, "arguments": json.dumps(args)}}]}
            stop = "tool_calls"
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        for frame in ({"choices": [{"index": 0, "delta": delta}]},
                      {"choices": [{"index": 0, "finish_reason": stop}]},
                      {"choices": [], "usage": {"prompt_tokens": 20, "completion_tokens": 5, "total_tokens": 25}}):
            self.wfile.write(("data: " + json.dumps(frame) + "\n\n").encode())
        self.wfile.write(b"data: [DONE]\n\n")


def config(dirpath, port):
    dirpath.mkdir(exist_ok=True)
    (dirpath / "settings.json").write_text('{"model":"fixture/local","limits":{"turns":5}}\n')
    (dirpath / "models.json").write_text(json.dumps({"providers": [{
        "id": "fixture", "protocol": "openai-chat-completions",
        "endpoint": f"http://127.0.0.1:{port}/v1/chat/completions",
        "credentialEnv": "BETA_FIXTURE_KEY",
        "models": [{"id": "local", "contextTokens": 16000, "maxOutputTokens": 512, "tools": True}],
    }]}))


def run(binary, work, agent, env, *args, key=None):
    result = subprocess.run([binary, "--agent-dir", agent, *args], cwd=work, env=env, text=True,
                            capture_output=True, timeout=135)
    stdout = result.stdout.replace(key, "[redacted]") if key else result.stdout
    stderr = result.stderr.replace(key, "[redacted]") if key else result.stderr
    check(result.returncode == 0, f"Pigo exit {result.returncode}: {stderr.strip()}")
    return stdout, stderr


def check_rpc(binary, work, agent, env):
    with subprocess.Popen([binary, "--agent-dir", agent, "--mode", "rpc"], cwd=work, env=env,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                          stderr=subprocess.PIPE) as process:
        buffer = bytearray()
        selector = selectors.DefaultSelector()
        selector.register(process.stdout, selectors.EVENT_READ)

        def request(request_id, method, **params):
            process.stdin.write((json.dumps({"id": request_id, "method": method, "params": params}) + "\n").encode())
            process.stdin.flush()

        def receive(deadline=None):
            if deadline is None:
                deadline = time.monotonic() + 12
            while b"\n" not in buffer:
                check(selector.select(max(0, deadline-time.monotonic())), "RPC response timed out")
                chunk = os.read(process.stdout.fileno(), 65536)
                check(chunk, "RPC closed prematurely")
                buffer.extend(chunk)
            line, _, tail = buffer.partition(b"\n")
            buffer[:] = tail
            return json.loads(line)

        try:
            request(1, "initialize", protocol_version=1)
            check(receive()["result"]["protocol_version"] == 1, "RPC handshake failed")
            request(2, "prompt", text="fixture_edit")
            check(receive()["result"]["accepted"], "RPC did not accept prompt")
            approved = False
            while True:
                frame = receive()
                if frame.get("method") == "tool/confirmation":
                    check(not approved and (work / "note.txt").read_text() == "beta fixture before\n",
                          "unexpected mutation before approval")
                    request(3, "tool/approve", approval_id=frame["params"]["approval_id"])
                    approved = True
                if frame.get("method") == "run/event" and frame["params"]["event"]["type"] == "run_finished":
                    check(frame["params"]["event"]["status"] == "succeeded", "RPC edit run failed")
                    break
            check(approved and (work / "note.txt").read_text() == "beta fixture after\n", "RPC edit did not apply")
            request(4, "shutdown")
            deadline = time.monotonic() + 12
            while True:
                frame = receive(deadline)
                # session/idle can arrive after run_finished and before the reply.
                if frame.get("id") == 4:
                    check(frame.get("result", {}).get("shutting_down") is True, "RPC shutdown was not acknowledged")
                    break
            check(process.wait(timeout=5) == 0, "RPC shutdown failed")
        finally:
            selector.close()
            if process.poll() is None:
                process.kill()


def check_interactive(binary, work, agent, env):
    result = subprocess.run([binary, "--agent-dir", agent, "--mode", "interactive", "--no-session"],
                            input="!!printf BETA_SHELL\n/exit\n", cwd=work, env=env, text=True,
                            capture_output=True, timeout=10)
    check(result.returncode == 0 and result.stdout.strip() == "BETA_SHELL"
          and "shell exit 0" in result.stderr, "installed interactive Shell check failed")


def test_upgrade(previous, installed, bundle, work, env, directory, port):
    agent = directory / "previous-agent"
    config(agent, port)
    project_config = work / ".pigo"
    project_config.mkdir()
    (project_config / "settings.json").write_text('{"limits":{"turns":4}}\n')
    run(previous, work, agent, env, "--trust-workspace")
    run(previous, work, agent, env, "--package-install", bundle / "examples" / "essentials")
    run(previous, work, agent, env, "--package-enable", "essentials@1.0.0")
    _, stderr = run(previous, work, agent, env, "-p", "remember anchor")
    initial_session = re.search(r"session ([A-Z2-7]{26})", stderr)
    check(initial_session is not None, "previous binary did not persist a session")
    session = initial_session[1]
    history, _ = run(previous, work, agent, env, "--history", session)
    root_checkpoint = history.splitlines()[1].split()[0]
    run(previous, work, agent, env, "--resume", session, "-p", "old branch")
    run(previous, work, agent, env, "--resume", session, "--branch", root_checkpoint, "-p", "new branch")
    backup = directory / "saved-previous-agent"
    shutil.copytree(agent, backup)

    upgraded, _ = run(installed, work, agent, env, "--resume", session, "-p", "resume_anchor")
    exported, _ = run(installed, work, agent, env, "--export-session", session)
    packages, _ = run(installed, work, agent, env, "--packages")
    settings, _ = run(installed, work, agent, env, "--show-config")
    check("BETA_RESUMED" in upgraded and all(label in exported for label in ("old branch", "new branch")),
          "candidate did not restore the previous session tree")
    check("essentials@1.0.0\tactive" in packages, "candidate did not load the previous package")
    check("limits.turns = 4" in settings, "candidate did not retain the previous project trust decision")

    post_upgrade = directory / "agent-after-beta"
    agent.rename(post_upgrade)
    shutil.copytree(backup, agent)
    restored, _ = run(previous, work, agent, env, "--resume", session, "-p", "resume_anchor")
    post_export, _ = run(installed, work, post_upgrade, env, "--export-session", session)
    check("BETA_RESUMED" in restored and "resume_anchor" in post_export, "rollback lost session data")
    print("upgrade/rollback passed: settings, both branches, package and post-upgrade backup", flush=True)


def smoke(bundle, directory, key=None, previous=None, go_fixture=False, require_tag=False, require_license=False):
    info = json.loads((bundle / "BUILDINFO.json").read_text())
    check((info["goos"], info["goarch"]) == runtime_target(), "candidate target metadata does not match runtime")
    check(bundle.name == f"pigo_{info['version']}_{info['goos']}_{info['goarch']}", "archive and build version differ")
    if require_tag:
        check(info["provenance"] == "git-tag" and re.fullmatch(r"[0-9a-f]{40}|[0-9a-f]{64}", info["commit"]),
              "candidate must be built from a release tag")
    if require_license:
        check(info["project_license_included"] and (bundle / "LICENSE").is_file() and (bundle / "LICENSE").stat().st_size > 0,
              "project LICENSE is required for public validation")
    installed = directory / "bin" / "pigo"
    installed.parent.mkdir()
    shutil.copy2(bundle / "pigo", installed)
    work = directory / "project"
    work.mkdir()
    (work / "note.txt").write_text("beta fixture before\n")
    agent = directory / "agent"
    env = no_go_env(directory, key)
    version, _ = run(installed, work, agent, env, "--version")
    check(version.strip() == f"pigo {info['version'][1:]} (commit {info['commit']})", "wrong binary version or commit")
    check("-mode" in run(installed, work, agent, env, "--help")[0], "candidate help is incomplete")
    for path in ("licenses/go/LICENSE", "licenses/golang.org/x/sys/LICENSE",
                 "licenses/golang.org/x/term/LICENSE", "README.md", "THIRD-PARTY.md"):
        check((bundle / path).stat().st_size > 0, f"missing bundled file {path}")
    notices = bundle / "docs" / "THIRD_PARTY_NOTICES.md"
    if not notices.is_file():
        notices = bundle / "THIRD_PARTY_NOTICES.md"
    check(notices.is_file() and notices.stat().st_size > 0, "missing bundled third-party notices")

    with ThreadingHTTPServer(("127.0.0.1", 0), FixtureModel) as server:
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            config(agent, server.server_port)
            text, _ = run(installed, work, agent, env, "-p", "fixture_read")
            check(text.strip() == "BETA_READ_OK", "installed read tool round trip failed")
            text, _ = run(installed, work, agent, env, "--mode", "json", "--no-session", "-p", "plain request")
            events = [json.loads(line) for line in text.splitlines()]
            check(events[0]["type"] == "run_started" and events[-1]["status"] == "succeeded", "JSON smoke failed")
            run(installed, work, agent, env, "--package-install", bundle / "examples" / "essentials")
            check("test-failures" in run(installed, work, agent, env, "--resources")[0], "installed package was not activated")
            check_rpc(installed, work, agent, env)
            check_interactive(installed, work, agent, env)
            print("installation passed: metadata, no-Go PATH, text/read, JSON, interactive Shell, RPC approval and sample package", flush=True)
            if previous:
                test_upgrade(previous, installed, bundle, work, env, directory, server.server_port)
        finally:
            server.shutdown()
            thread.join()

    if key:
        for route in ("deepseek/deepseek-flash", "deepseek-messages/deepseek-flash"):
            for attempt in range(3):
                try:
                    text, _ = run(installed, work, agent, env, "--no-session", "--mode", "json", "--model", route,
                                  "-p", "用一句话解释 Go context 的用途。", key=key)
                    break
                except RuntimeError as err:
                    if "HTTP transport error" not in str(err) or attempt == 2:
                        raise
                    time.sleep(attempt + 1)
            events = [json.loads(line) for line in text.splitlines()]
            check(events[-1]["status"] == "succeeded"
                  and any(e["type"] == "text_delta" and e.get("text") for e in events)
                  and any(e.get("usage", {}).get("total_tokens", 0) > 0 for e in events),
                  f"real model did not return streaming text and usage: {route}")
            print(f"official provider passed: {route}", flush=True)
        fixture = directory / "model-repair"
        shutil.copytree(bundle / "testdata" / "repair", fixture)
        before = {name.relative_to(fixture): name.read_bytes() for name in fixture.rglob("*") if name.is_file()}
        go = shutil.which("go") if go_fixture else None
        if go_fixture:
            check(go is not None, "--go-fixture needs a separate Go toolchain on the verifier PATH")
            failed = subprocess.run([go, "test", "./..."], cwd=fixture, capture_output=True, timeout=90)
            check(failed.returncode != 0 and b"Total(7, 3) = 4, want 10" in failed.stdout,
                  "fixture did not start with the expected failure")
        run(installed, fixture, agent, env, "--model", "deepseek/deepseek-flash", "--allow-write",
            "--no-session", "-p", "Read total_test.go and total.go. Use edit to change only the subtraction in Total into addition. "
            "Do not change tests or other files. Explain the change in one sentence.", key=key)
        after = {name.relative_to(fixture): name.read_bytes() for name in fixture.rglob("*") if name.is_file()}
        expected = dict(before)
        path = Path("total.go")
        expected[path] = before[path].replace(b"return first - second", b"return first + second", 1)
        check(after == expected, "real model repair did not produce the exact expected file change")
        if go:
            passed = subprocess.run([go, "test", "./..."], cwd=fixture, capture_output=True, timeout=90)
            check(passed.returncode == 0, "modified fixture tests did not pass")
        print("official model repair passed: only total.go changed" + (" and go test passed" if go else ""), flush=True)

    installed.unlink()
    check(not installed.exists(), "uninstall did not remove the candidate binary")
    check((agent / "settings.json").is_file(), "uninstall removed user configuration")
    print("uninstall passed: binary removed and user state retained", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("dist", type=Path)
    parser.add_argument("--previous", type=Path, help="previous compatible Pigo binary for upgrade rehearsal")
    parser.add_argument("--live", action="store_true", help="use DEEPSEEK_API_KEY from the launcher environment")
    parser.add_argument("--go-fixture", action="store_true", help="with --live, independently run the Go fixture tests")
    parser.add_argument("--require-tag", action="store_true", help="require exact Git tag provenance")
    parser.add_argument("--require-license", action="store_true", help="require the project license in the archive")
    args = parser.parse_args()
    if args.go_fixture and not args.live:
        parser.error("--go-fixture requires --live")
    platform_suffix = "_" + "_".join(str(part) for part in runtime_target()) + ".tar.gz"
    manifest = verify_archives(args.dist)
    names = [name for name in manifest if name.endswith(platform_suffix)]
    check(len(names) == 1, f"no candidate for {platform_suffix}")
    key = os.getenv("DEEPSEEK_API_KEY") if args.live else None
    if args.live:
        check(bool(key), "set DEEPSEEK_API_KEY to run the real-provider gate")
    with tempfile.TemporaryDirectory(prefix="pigo-beta-") as tmp:
        directory = Path(tmp)
        archive = args.dist / names[0]
        smoke(unpack(archive, directory), directory, key, args.previous.resolve() if args.previous else None,
              args.go_fixture, args.require_tag, args.require_license)


if __name__ == "__main__":
    main()
