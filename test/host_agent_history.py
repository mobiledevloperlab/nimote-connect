"""Offline acceptance of a built Connect Host, with isolated ACP processes."""
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
import time
from urllib.parse import urlencode

# The child validates the exact native ID, directory and method. No model calls.
PEER = r'''
import json, os, sys
agent = os.path.basename(sys.argv[0])
expected = {"gemini":["--acp"], "kimi":["acp"], "dsh":["--profile","acp"]}
if sys.argv[1:] != expected[agent]:
    sys.exit(2)
for line in sys.stdin:
    req = json.loads(line)
    method, params = req["method"], req["params"]
    with open(os.path.join(os.environ["HOME"], "calls"), "a") as log:
        print(agent, method, file=log)
    if method == "initialize":
        caps = {"sessionCapabilities": {"list": {}}}
        if agent == "kimi":
            caps["sessionCapabilities"]["resume"] = {}
        elif agent == "gemini":
            caps["loadSession"] = True
        result = {"protocolVersion": 1, "agentCapabilities": caps}
    elif method == "session/list":
        result = {"sessions":[{"sessionId":agent+"-saved", "cwd":params.get("cwd", os.getcwd())}]}
    elif (agent, method) in [("gemini","session/load"), ("kimi","session/resume")]:
        if params["sessionId"] == "mismatch":
            print(json.dumps({"jsonrpc":"2.0","id":req["id"],"result":{"sessionId":"wrong"}}),flush=True)
            continue
        if params["sessionId"] != agent+"-saved" or params["cwd"] != os.getcwd():
            sys.exit(3)
        if method == "session/load":
            print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{
                "sessionId":params["sessionId"], "update":{"sessionUpdate":"agent_message_chunk",
                "content":{"type":"text","text":"saved response"}}}}), flush=True)
        result = {}
    else:
        sys.exit(4)
    print(json.dumps({"jsonrpc":"2.0","id":req["id"],"result":result}), flush=True)
'''


def check(binary):
    with tempfile.TemporaryDirectory() as tmp:
        home = Path(tmp).resolve()
        config = home / ("Library/Application Support" if sys.platform == "darwin" else ".config")
        state = config / "nimotehost"
        state.mkdir(mode=0o700, parents=True)
        repo = home / "repo"
        repo.mkdir()
        for tool in ["gemini", "kimi", "dsh", "pi"]:
            exe = home / tool
            exe.write_text("#!" + sys.executable + "\n" + PEER)
            exe.chmod(0o700)
        env = dict(HOME=str(home), PATH=str(home), XDG_CONFIG_HOME=str(config))
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        for name, data in [("config", {"port": port}), ("tools", {"disable_shell": True})]:
            path = state / (name + ".json")
            path.write_text(json.dumps(data))
            path.chmod(0o600)

        def rpc(path, body=None, *, reject=False):
            req = {"method": "GET" if body is None else "POST", "path": path}
            if body is not None:
                req["body"] = body
            res = subprocess.run([binary, "rpc"], cwd=repo, env=env, text=True,
                                 input=json.dumps(req), capture_output=True, timeout=15)
            if reject:
                assert res.returncode, res.stdout
                return
            res.check_returncode()
            return json.loads(res.stdout)

        server = subprocess.Popen([binary, "start"], cwd=repo, env=env)
        try:
            for _ in range(80):
                try:
                    caps = rpc("/v1/capabilities")
                    break
                except subprocess.CalledProcessError:
                    time.sleep(0.1)
            else:
                raise RuntimeError("Host did not start")
            assert caps["features"]["agent_history_v1"], caps["features"]
            assert not caps["features"].get("pi_history_v1")
            query = urlencode({"directory": str(repo), "agent": "all"})
            page = rpc("/v1/agent-history?" + query)
            assert not page["partial"], page
            rows = {item["agent"]: item for item in page["items"]}
            assert set(rows) == {"gemini-cli", "kimi-code", "deepseek-harness"}, rows
            for provider, tool in [("gemini-cli", "gemini"), ("kimi-code", "kimi"), ("deepseek-harness", "dsh")]:
                item = rows[provider]
                assert item["resumable"] == (tool != "dsh"), item
                query = urlencode({"directory": str(repo), "agent": provider})
                direct = rpc("/v1/agent-history?agent=" + provider)
                assert direct["items"][0]["conversation_id"] == tool+"-saved"
                assert item["session_capabilities"]["history"] == ("conditional" if tool == "gemini" else "unsupported")
                history = rpc("/v1/agent-history/" + tool + "-saved?" + query, reject=tool != "gemini")
                if tool == "gemini":
                    assert history["items"][0]["text"] == "saved response", history
                body = {"kind":"agent", "agent":provider, "directory":str(repo),
                        "interaction":"structured", "execution_policy":"smart",
                        "resume":{"conversation_id":tool+"-saved"}}
                session = rpc("/v1/sessions", body, reject=tool == "dsh")
                if tool != "dsh":
                    assert session["conversation_id"] == tool+"-saved", session
                    assert session["interaction"] == "structured"
                    assert rpc("/v1/sessions/" + session["id"] + "/agent-state")["ready"]
                    assert rpc("/v1/sessions", body)["id"] == session["id"]
                    rpc("/v1/sessions/" + session["id"] + "/cancel", {})
                    body["resume"]["conversation_id"] = "mismatch"
                    rpc("/v1/sessions", body, reject=True)
            calls = (home / "calls").read_text().splitlines()
            assert "kimi session/load" not in calls
            assert "dsh session/load" not in calls and "dsh session/resume" not in calls
            assert not any(call.endswith(" session/new") for call in calls)
            print("PASS Connect Host history, replay, exact resume, reuse and unsupported methods")
        finally:
            server.terminate()
            try:
                server.wait(timeout=10)
            except subprocess.TimeoutExpired:
                server.kill()
                server.wait()


if __name__ == "__main__":
    check(str(Path(sys.argv[1]).resolve(strict=True)))
