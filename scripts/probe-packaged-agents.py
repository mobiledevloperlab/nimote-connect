#!/usr/bin/env python3
"""Exercise installed Agent handshakes and policy selection through a packaged Host."""
import argparse
import json
import os
from pathlib import Path
import shutil
import socket
import subprocess
import sys
import tempfile
import time


def write_json(path, value):
    path.write_text(json.dumps(value), encoding="utf-8")
    path.chmod(0o600)


def probe(binary, providers):
    with tempfile.TemporaryDirectory(prefix="nimote-native-agent-") as temp:
        home = Path(temp) / "home"
        config = home / ("Library/Application Support" if sys.platform == "darwin" else ".config")
        state = config / "nimotehost"
        state.mkdir(mode=0o700, parents=True)
        workspace = home / "workspace"
        workspace.mkdir()
        subprocess.run(["git", "init", "--quiet", workspace], check=True)

        # Empty profile and no inherited API credentials. No prompts are sent.
        env = {key: os.environ[key] for key in ("PATH", "LANG", "LC_ALL", "TMPDIR") if key in os.environ}
        env.update(HOME=str(home), XDG_CONFIG_HOME=str(config),
                   XDG_DATA_HOME=str(home / ".local/share"), XDG_CACHE_HOME=str(home / ".cache"))
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            port = listener.getsockname()[1]
        write_json(state / "config.json", {"port": port, "log_level": "error"})
        write_json(state / "tools.json", {"disable_shell": True})

        def rpc(method, path, body=None):
            call = {"method": method, "path": path}
            if body is not None:
                call["body"] = body
            result = subprocess.run([binary, "rpc"], input=json.dumps(call), text=True,
                                    env=env, capture_output=True, timeout=30, cwd=workspace)
            if result.returncode:
                raise RuntimeError(result.stderr.strip())
            return json.loads(result.stdout)

        def sessions(provider):
            failed = False
            executable = "claude-agent-acp" if provider == "claude" else provider
            for tool in (["claude", executable] if provider == "claude" else [executable]):
                if not shutil.which(tool, path=env.get("PATH")):
                    print(f"UNVERIFIED {provider}: {tool} missing", flush=True)
                    return False
                info = subprocess.run([tool, "--version"], text=True, env=env,
                                      capture_output=True, timeout=15, cwd=workspace)
                info.check_returncode()
                print(f"CLI {tool}: {info.stdout.strip()}", flush=True)

            for policy in ("confirm", "smart", "auto"):
                sid = ""
                try:
                    session = rpc("POST", "/v1/sessions", {
                        "kind": "agent", "agent": provider, "interaction": "structured",
                        "execution_policy": policy, "directory": str(workspace),
                    })
                    sid = session["id"]
                    for _ in range(240):
                        snapshot = rpc("GET", f"/v1/sessions/{sid}/agent-state")
                        if snapshot["ready"]:
                            break
                        if snapshot["status"] in ("failed", "disconnected"):
                            raise RuntimeError(f"adapter {snapshot['status']}")
                        time.sleep(0.25)
                    else:
                        raise RuntimeError("adapter readiness timeout")
                    current = rpc("GET", f"/v1/sessions/{sid}")
                    if (current["execution_policy"] != policy or current["interaction"] != "structured"
                            or not current.get("conversation_id")):
                        raise RuntimeError("native conversation or policy missing")
                    print(f"PASS {provider}/{policy}: ready, native conversation, retained policy", flush=True)
                except (RuntimeError, subprocess.SubprocessError, KeyError, ValueError) as exc:
                    print(f"FAIL {provider}/{policy}: {exc}", flush=True)
                    failed = True
                finally:
                    if sid:
                        rpc("POST", f"/v1/sessions/{sid}/cancel")
            return not failed

        with (Path(temp) / "host.log").open("w+") as log:
            process = subprocess.Popen([binary, "start"], cwd=workspace, env=env,
                                       stdout=log, stderr=subprocess.STDOUT)
            try:
                for _ in range(100):
                    try:
                        caps = rpc("GET", "/v1/capabilities")
                        break
                    except RuntimeError:
                        if process.poll() is not None:
                            log.seek(0)
                            raise RuntimeError(log.read())
                        time.sleep(0.1)
                else:
                    raise RuntimeError("Host readiness timeout")
                print(f"Host {caps['version']} ({caps['platform']}/{caps['arch']})", flush=True)
                return all([sessions(provider) for provider in providers])
            finally:
                process.terminate()
                try:
                    process.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=lambda path: Path(path).resolve(strict=True))
    parser.add_argument("providers", nargs="+", choices=("codex", "claude", "opencode"))
    args = parser.parse_args()
    sys.exit(0 if probe(args.binary, args.providers) else 1)
