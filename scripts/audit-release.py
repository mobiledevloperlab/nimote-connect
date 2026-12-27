#!/usr/bin/env python3
"""Verify the actual release archive on any supported build host."""
import argparse
import hashlib
import json
from pathlib import Path, PurePosixPath
import re
import struct
import sys
import tarfile
import zipfile

HOST = "github.com/mobiledevloperlab/nimotehost"
CONNECT = "github.com/mobiledevloperlab/nimote-connect"
DIGEST = re.compile(r"[0-9a-f]{64}")
METADATA = {"BUILD.json", "SHA256SUMS", "GUI-MODULES.json", "MODULES.json", "dependencies.json",
            "Info.plist", "nimoteconn.desktop"}
PRIVATE_NAMES = {
    "nimote-connect": b"github.com/mobiledevloperlab/nimote-connect/internal/cli.RunAs",
    "nimotehost": b"github.com/mobiledevloperlab/nimote-connect/internal/githubworkflow.(*workflow).CreateGitHubTask",
    "NimoteConn": b"main.connectPanel",
}


def check(condition, message):
    if not condition:
        raise ValueError(message)


def file_hash(source):
    digest = hashlib.sha256()
    for chunk in iter(lambda: source.read(1 << 20), b""):
        digest.update(chunk)
    return digest.hexdigest()


def collect(archive, prefix):
    metadata, digests, executables = {}, {}, {}

    def add(raw, source):
        name = PurePosixPath(raw)
        check(not name.is_absolute() and ".." not in name.parts and "\\" not in raw,
              f"unsafe member: {raw}")
        if prefix:
            check(name.parts[0] == prefix and len(name.parts) > 1, f"unexpected member: {raw}")
            name = PurePosixPath(*name.parts[1:])
        key = str(name)
        check(key not in digests, f"duplicate member: {raw}")
        if name.name in METADATA:
            data = source.read(4 * 1024 * 1024 + 1)
            check(len(data) <= 4 * 1024 * 1024, f"metadata too large: {key}")
            metadata[key] = data
            digests[key] = hashlib.sha256(data).hexdigest()
        elif prefix and name.name in PRIVATE_NAMES:
            header = source.read(16)
            digest = hashlib.sha256(header)
            needle = PRIVATE_NAMES[name.name]
            previous, exposed = header, False
            for chunk in iter(lambda: source.read(1 << 20), b""):
                digest.update(chunk)
                exposed |= needle in previous + chunk
                previous = chunk[-len(needle):]
            executables[key] = (header, exposed)
            digests[key] = digest.hexdigest()
        else:
            digests[key] = file_hash(source)

    if archive.name.endswith(".zip"):
        with zipfile.ZipFile(archive) as contents:
            for member in contents.infolist():
                if member.is_dir():
                    continue
                mode = (member.external_attr >> 16) & 0o170000
                check(mode in (0, 0o100000), f"non-regular member: {member.filename}")
                with contents.open(member) as source:
                    add(member.filename, source)
    else:
        with tarfile.open(archive, "r|gz") as contents:
            for member in contents:
                if member.isdir():
                    continue
                check(member.isfile(), f"non-regular member: {member.name}")
                with contents.extractfile(member) as source:
                    add(member.name, source)
    return metadata, digests, executables


def check_macho(executables, binary, arch, obfuscated):
    header, exposed = executables[binary]
    check(len(header) == 16, f"truncated Mach-O header: {binary}")
    magic, cpu, _, kind = struct.unpack("<4I", header)
    check((magic, cpu, kind) == (0xfeedfacf, {"amd64": 0x1000007, "arm64": 0x100000c}[arch], 2),
          f"unexpected Mach-O executable for {arch}: {binary}")
    if obfuscated:
        check(not exposed, f"unobfuscated private symbol in {binary}")


def check_manifest(metadata, digests, root=""):
    manifest = root + "SHA256SUMS"
    expected = {}
    for line in metadata[manifest].decode("utf-8").splitlines():
        digest, name = line.split("  ", 1)
        key = root + name.removeprefix("./")
        check(DIGEST.fullmatch(digest) and key not in expected, f"invalid checksum entry: {name}")
        expected[key] = digest
    actual = {name: digest for name, digest in digests.items()
              if name.startswith(root) and name != manifest}
    absent, extra = expected.keys() - actual.keys(), actual.keys() - expected.keys()
    check(not absent and not extra,
          f"{manifest} coverage mismatch: missing={sorted(absent)[:4]} ({len(absent)}), "
          f"unlisted={sorted(extra)[:4]} ({len(extra)})")
    for name, digest in actual.items():
        check(expected[name] == digest, f"SHA-256 mismatch: {name}")


def check_build(record, digests, binary, package, version, platform):
    build = record.get("Build", record)
    info = record["BuildInfo"]
    settings = {entry["Key"]: entry["Value"] for entry in info["Settings"]}
    check(info["Path"] == package, f"unexpected Go entry point: {binary}")
    check(build["Version"] == version, f"wrong version: {binary}")
    check((settings["GOOS"], settings["GOARCH"]) == platform, f"wrong platform: {binary}")
    check(build["SHA256"] == digests[binary], f"wrong executable checksum: {binary}")
    deps = info.get("Deps") or []
    check(all(not dep.get("Replace") for dep in deps), f"module replacement: {binary}")
    return {(dep["Path"], dep["Version"]) for dep in deps}


def license_present(digests, prefix):
    return any(name.startswith(prefix) and name[len(prefix):].lower().startswith(("license", "copying"))
               for name in digests)


def audit(archive, require_obfuscated=False, require_connect_license=False):
    name = archive.name.removesuffix(".tar.gz").removesuffix(".zip")
    prefix, os_name, arch = name.rsplit("-", 2)
    connect_bundle = prefix.startswith("nimote-connect-")
    cli = connect_bundle and not prefix.startswith("nimote-connect-gui-")
    desktop = prefix.startswith("nimotehost-gui-")
    flavor = ("nimote-connect-" if cli else "nimote-connect-gui-" if connect_bundle
              else "nimotehost-gui-" if desktop else "nimotehost-")
    check(prefix.startswith(flavor), "unrecognized archive filename")
    version = prefix.removeprefix(flavor)
    sidecar = archive.with_name(archive.name + ".sha256").read_text(encoding="utf-8").split()
    with archive.open("rb") as source:
        check(sidecar == [file_hash(source), archive.name],
              "archive sidecar mismatch")
    metadata, digests, executables = collect(archive, name if connect_bundle else None)
    check_manifest(metadata, digests)

    host_root = "host/" if connect_bundle else ""
    host = json.loads(metadata[host_root + "BUILD.json"])
    binary = host_root + ("nimotehost.exe" if os_name == "windows" else "nimotehost")
    host_version = version
    if connect_bundle:
        host_release_version = (Path(__file__).resolve().parents[1] / "config/host-release-version.txt").read_text(encoding="utf-8").strip()
        host_version = f"{host_release_version}+connect.{version}"
    deps = check_build(host, digests, binary,
                       (CONNECT if connect_bundle else HOST) + "/cmd/nimotehost",
                       host_version, (os_name, arch))
    check(host["Edition"] == ("connect" if connect_bundle else "community") and
          host["Protocol"] == host["MinProtocol"] == 1, "unexpected Host edition or protocol")
    check((host["OS"], host["Arch"]) == (os_name, arch), "Host manifest platform mismatch")
    check(all(host_root + name in digests for name in ("LICENSE", "NOTICE", "MODULES.json")),
          "incomplete Host distribution")
    obfuscated = False
    if connect_bundle:
        check_manifest(metadata, digests, host_root)
        installer = "install.ps1" if os_name == "windows" else "install.sh"
        check(installer in digests and "THIRD_PARTY_NOTICES.md" in digests,
              "missing installer or notices")
        if require_connect_license:
            check(all(name in digests for name in ("LICENSE", "NOTICE")),
                  "missing Nimote Connect license or notice")
        pin = (Path(__file__).resolve().parents[1] / "config/host-source-revision.txt").read_text(encoding="utf-8").strip()
        check(any(module == HOST and version.endswith("-" + pin[:12]) for module, version in deps),
              "Connect Host Go module pin mismatch")
        connect = json.loads(metadata["BUILD.json"])
        connect_binary = "nimote-connect.exe" if os_name == "windows" else "nimote-connect"
        deps |= check_build(connect, digests, connect_binary,
                            CONNECT + "/cmd/nimote-connect", version, (os_name, arch))
        obfuscated = "ObfuscatedBuildInfo" in connect["Build"]
        if obfuscated:
            check(connect["Build"]["ObfuscatedBuildInfo"] == connect["BuildInfo"], "inconsistent build metadata")
        if os_name == "darwin":
            check_macho(executables, "nimote-connect", arch, obfuscated)
            check_macho(executables, binary, arch, obfuscated)
        license_paths = [f"licenses/{module}@{version}/" for module, version in sorted(deps)]
    else:
        check(version.endswith("-community"), "Community version suffix missing")
        approved = {(dep["module"], dep["version"]): dep["directory"]
                    for dep in json.loads(metadata["licenses/dependencies.json"])}
        check(deps <= approved.keys(), "linked Host dependency missing from license inventory")
        license_paths = [f"licenses/{approved[dep]}/" for dep in sorted(deps)]

    if require_obfuscated:
        check(obfuscated and os_name == "darwin", "expected an obfuscated Connect macOS archive")
    license_paths.append("licenses/go/")
    gui_manifest = host_root + "GUI-MODULES.json"
    if gui_manifest in metadata:
        check(not cli, "CLI archive contains a desktop distribution")
        license_paths.extend(
            f"{host_root}licenses-gui/{dep['module']}@{dep['version']}/"
            for dep in json.loads(metadata[gui_manifest]))
        if connect_bundle and os_name == "darwin":
            import plistlib

            app_root = host_root + "NimoteConn.app/Contents/"
            plist = plistlib.loads(metadata[app_root + "Info.plist"])
            for key in ("CFBundleName", "CFBundleDisplayName", "CFBundleExecutable"):
                check(plist[key] == "NimoteConn", f"incorrect NimoteConn branding in {key}")
            check(plist["CFBundleIdentifier"] == "com.nimote.conn.desktop", "incorrect NimoteConn bundle ID")
            if re.fullmatch(r"\d+\.\d+\.\d+(?:-(?:beta|rc)\.\d+)?", version):
                check(plist["CFBundleShortVersionString"] == version.split("-", 1)[0],
                      "incorrect NimoteConn macOS bundle version")
            gui = "NimoteConn.app/Contents/MacOS/NimoteConn"
            check_macho(executables, host_root + gui, arch, obfuscated)
            check(digests[app_root + "MacOS/nimotehost"] == digests[binary],
                  "desktop bundle contains a different Host executable")
        elif connect_bundle and os_name == "linux":
            entry = metadata[host_root + "nimoteconn.desktop"].decode().splitlines()
            check(all(line in entry for line in ("Name=NimoteConn", "Exec=nimoteconn-gui", "Icon=nimoteconn")),
                  "incorrect NimoteConn desktop entry")
            gui = "nimoteconn-gui"
        elif connect_bundle and os_name == "windows":
            gui = "nimoteconn-gui.exe"
        else:
            gui = {"darwin": "NimoteHost.app/Contents/MacOS/nimotehost-gui",
                   "linux": "nimotehost-gui", "windows": "nimotehost-gui.exe"}[os_name]
        check(host_root + gui in digests, "GUI manifest without desktop executable")
    elif desktop:
        raise ValueError("desktop archive missing GUI manifest")
    for prefix in license_paths:
        check(license_present(digests, prefix), f"missing dependency license: {prefix}")
    print(f"PASS {archive.name}: {len(digests)} files, {len(license_paths)} license groups")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--require-obfuscated", action="store_true", help="require Connect macOS Garble artifacts")
    parser.add_argument("--require-connect-license", action="store_true",
                        help="require the Nimote Connect license and notice in Connect archives")
    parser.add_argument("archives", nargs="+", type=Path)
    args = parser.parse_args()
    failed = False
    for archive in args.archives:
        try:
            audit(archive, args.require_obfuscated, args.require_connect_license)
        except (OSError, KeyError, ValueError, tarfile.TarError, zipfile.BadZipFile) as exc:
            print(f"FAIL {archive.name}: {exc}", file=sys.stderr)
            failed = True
    return int(failed)


if __name__ == "__main__":
    sys.exit(main())
