#!/usr/bin/env python3
"""Run real fixture daemons while isolating launchd/systemd from the user account."""
import os
import pathlib
import json
import shlex
import signal
import subprocess
import sys
import time

state = pathlib.Path(os.environ["NIMOTE_FIXTURE_SERVICES"])
home = pathlib.Path(os.environ["HOME"])
args = sys.argv[1:]
manager = pathlib.Path(sys.argv[0]).name
if manager == "systemctl":
    assert args.pop(0) == "--user"
command = args.pop(0)
target = args[-1] if args else ""
host = "nimotehost" in target or "nimote-host" in target
name = "host" if host else "connect"
pid_file = state / (name + ".pid")


def native_launchd(command, target):
    domain = f"gui/{os.getuid()}"
    launchctl = "/bin/launchctl"
    if command == "print" and target == domain:
        return subprocess.call([launchctl, command, target])

    original = pathlib.Path(target).name.removesuffix(".plist")
    labels = {
        "com.nimotehost": "host",
        "com.nimote.connect": "connect",
    }
    if original not in labels:
        raise SystemExit("unexpected fixture service label")
    name = labels[original]
    label = f"com.nimote.acceptance.{state.parent.parent.name}.{name}"
    service = f"{domain}/{label}"
    if command == "kickstart":
        return subprocess.call([launchctl, command, "-k", service])
    if command in ("bootout", "print"):
        return subprocess.call([launchctl, command, service])
    if command != "bootstrap":
        raise SystemExit("unexpected fixture launchctl command")

    failure = state / "fail-host-once"
    if name == "host" and failure.exists():
        failure.unlink()
        return 1
    definition = json.loads(subprocess.check_output(
        ["/usr/bin/plutil", "-convert", "json", "-o", "-", target]))
    binary = pathlib.Path(definition["ProgramArguments"][0]).resolve()
    if definition["Label"] != original or not binary.is_relative_to(home.resolve()):
        raise SystemExit("fixture job must run the installed executable under the temporary home")

    definition["Label"] = label
    definition["EnvironmentVariables"] = {
        **definition.get("EnvironmentVariables", {}),
        **{key: value for key, value in os.environ.items()
           if key.startswith("NIMOTE_WORKFLOW_") or key in (
               "HOME", "PATH", "XDG_CONFIG_HOME", "SHELL",
               "NIMOTE_CONNECT_ENABLE_PUBLIC_TRANSPORT")},
    }
    definition["StandardOutPath"] = str(state / f"{name}.log")
    definition["StandardErrorPath"] = definition["StandardOutPath"]
    fixture_plist = state / f"{label}.plist"
    fixture_plist.write_text(json.dumps(definition), encoding="utf-8")
    subprocess.run(["/usr/bin/plutil", "-convert", "xml1", str(fixture_plist)], check=True)
    return subprocess.call([launchctl, command, domain, str(fixture_plist)])


if manager == "launchctl" and os.environ.get("NIMOTE_TEST_NATIVE_LAUNCHD") == "1":
    sys.exit(native_launchd(command, target))

if command == "print" and target.count("/") == 1:
    sys.exit(0)
if command in ("show-environment", "daemon-reload", "enable"):
    sys.exit(0)
if command in ("print", "is-active"):
    sys.exit(0 if pid_file.exists() else 1)
if command in ("bootout", "stop", "disable", "restart", "kickstart"):
    if pid_file.exists():
        try:
            os.kill(int(pid_file.read_text()), signal.SIGTERM)
        except ProcessLookupError:
            pass
        pid_file.unlink()
        time.sleep(0.25)
if command in ("bootstrap", "restart", "kickstart"):
    failure = state / "fail-host-once"
    if host and failure.exists():
        failure.unlink()
        sys.exit(1)
    env = dict(os.environ)
    if manager == "launchctl":
        if command == "kickstart":
            target = str(home / "Library/LaunchAgents" / (target.split("/")[-1] + ".plist"))
        program = json.loads(subprocess.check_output(
            ["/usr/bin/plutil", "-extract", "ProgramArguments", "json", "-o", "-", target]))
        environment = subprocess.run(
            ["/usr/bin/plutil", "-extract", "EnvironmentVariables", "json", "-o", "-", target],
            capture_output=True)
        if environment.returncode == 0:
            env.update(json.loads(environment.stdout))
    else:
        unit = pathlib.Path(env["XDG_CONFIG_HOME"]) / "systemd/user" / target
        lines = unit.read_text().splitlines()
        program = shlex.split(next(line.split("=", 1)[1] for line in lines if line.startswith("ExecStart=")))
    with (state / (name + ".log")).open("ab") as log:
        child = subprocess.Popen(program, env=env, stdin=subprocess.DEVNULL,
                                 stdout=log, stderr=log, start_new_session=True)
    pid_file.write_text(str(child.pid))
