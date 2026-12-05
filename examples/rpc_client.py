#!/usr/bin/env python3
"""Send one prompt to Pigo RPC. Decline all proposed tool mutations."""

import argparse
import json
import subprocess


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--pigo", default="./pigo")
    parser.add_argument("--model")
    parser.add_argument("prompt")
    args = parser.parse_args()
    command = [args.pigo, "--mode", "rpc"]
    if args.model:
        command += ["--model", args.model]
    with subprocess.Popen(command, text=True, stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        def send(request_id, method, **params):
            child.stdin.write(json.dumps({"id": request_id, "method": method, "params": params}) + "\n")
            child.stdin.flush()

        def receive():
            line = child.stdout.readline()
            if not line:
                raise RuntimeError("Pigo RPC disconnected")
            return json.loads(line)

        send(1, "initialize", protocol_version=1)
        handshake = receive()
        if handshake.get("result", {}).get("protocol_version") != 1:
            raise RuntimeError(f"incompatible handshake: {handshake}")
        send(2, "prompt", text=args.prompt)
        next_id = 3
        while True:
            frame = receive()
            if "error" in frame:
                raise RuntimeError(frame["error"])
            method = frame.get("method")
            if method == "tool/confirmation":
                send(next_id, "tool/deny", approval_id=frame["params"]["approval_id"])
                next_id += 1
            elif method == "run/rejected":
                raise RuntimeError("Pigo rejected the run at startup; see stderr")
            elif method == "run/event":
                event = frame["params"]["event"]
                if event["type"] == "text_delta":
                    print(event.get("text", ""), end="", flush=True)
                elif event["type"] == "run_finished":
                    print()
                    status = event["status"]
                    break
        send(next_id, "shutdown")
        # Notifications such as session/idle can precede the shutdown reply.
        while (frame := receive()).get("id") != next_id:
            if "error" in frame:
                raise RuntimeError(frame["error"])
        if frame.get("result", {}).get("shutting_down") is not True:
            raise RuntimeError("shutdown was not acknowledged")
        return 0 if status == "succeeded" else 1


if __name__ == "__main__":
    raise SystemExit(main())
