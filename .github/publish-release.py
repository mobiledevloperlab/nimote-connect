"""Publish verified artifacts from a manually selected default-branch build."""

import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile


PUBLIC_VERSION = re.compile(
    r"(?:0|[1-9][0-9]*)(?:\.(?:0|[1-9][0-9]*)){2}(?:-(beta|rc)\.[1-9][0-9]*)?"
)


def expected_archives(version):
    for system in ("darwin", "linux", "windows"):
        for arch in ("amd64", "arm64"):
            suffix = "zip" if system == "windows" else "tar.gz"
            yield f"nimote-connect-{version}-{system}-{arch}.{suffix}"
            if system != "windows":
                yield f"nimote-connect-commercial-{version}-{system}-{arch}.tar.gz"


def verify_assets(directory, version):
    files = {}
    for path in directory.rglob("*"):
        if path.is_symlink():
            raise ValueError(f"Unexpected symlink in build artifacts: {path.name}")
        if path.is_file():
            if path.name in files:
                raise ValueError(f"Duplicate build asset: {path.name}")
            files[path.name] = path

    archives = list(expected_archives(version))
    expected = set(archives) | {name + ".sha256" for name in archives}
    if set(files) != expected:
        missing = sorted(expected - files.keys())
        unexpected = sorted(files.keys() - expected)
        raise ValueError(f"Build assets do not match {version}. Missing: {missing}. Unexpected: {unexpected}.")

    for name in archives:
        with files[name].open("rb") as source:
            digest = hashlib.file_digest(source, "sha256").hexdigest()
        if files[name + ".sha256"].read_text(encoding="utf-8").split() != [digest, name]:
            raise ValueError(f"SHA-256 or filename mismatch for {name}")
    return [files[name] for name in sorted(files)]


def verify_run(run, repo, branch):
    if (
        run["path"].split("@", 1)[0] != ".github/workflows/ci.yml"
        or run["head_repository"]["full_name"] != repo
        or run["head_branch"] != branch
        or run["event"] not in ("push", "workflow_dispatch")
        or run["conclusion"] != "success"
    ):
        raise ValueError("Select a successful Build and test run from the default branch of this repository.")
    commit = run["head_sha"]
    if not re.fullmatch(r"[0-9a-f]{40}", commit):
        raise ValueError("The build run has no valid source commit.")
    return commit


def main():
    repo = os.environ["GH_REPO"]
    run_id = os.environ["BUILD_RUN_ID"]
    version = os.environ["RELEASE_VERSION"]
    mark_latest = os.environ["MARK_LATEST"] == "true"
    match = PUBLIC_VERSION.fullmatch(version)
    if not re.fullmatch(r"[1-9][0-9]*", run_id) or not match:
        raise ValueError("Enter a build run ID and a stable, beta.N or rc.N version.")
    if mark_latest and match[1]:
        raise ValueError("Only stable versions can be marked Latest.")

    run = json.loads(subprocess.check_output(["gh", "api", f"repos/{repo}/actions/runs/{run_id}"]))
    commit = verify_run(run, repo, os.environ["DEFAULT_BRANCH"])
    subprocess.run(["git", "merge-base", "--is-ancestor", commit, "HEAD"], check=True)
    tag = f"v{version}"
    existing_tag = subprocess.run(
        ["git", "ls-remote", "--exit-code", "--refs", "origin", f"refs/tags/{tag}"],
        capture_output=True, text=True,
    )
    if existing_tag.returncode == 0:
        raise ValueError(f"{tag} already exists. Choose a new version.")
    if existing_tag.returncode != 2:
        raise ValueError(f"Could not check remote tags: {existing_tag.stderr.strip()}")

    with tempfile.TemporaryDirectory() as scratch:
        scratch = Path(scratch)
        artifact_dir = scratch / "artifacts"
        subprocess.run([
            "gh", "run", "download", run_id, "--repo", repo, "--dir", str(artifact_dir),
            "--pattern", f"nimote-connect-commercial-{version}-*",
        ], check=True)
        assets = verify_assets(artifact_dir, version)
        notes = subprocess.run(
            ["git", "show", f"{commit}:docs/releases/{tag}.md"], capture_output=True, text=True,
        )
        notes_file = scratch / "notes.md"
        notes_file.write_text(
            notes.stdout if notes.returncode == 0
            else f"Download the archive and matching SHA-256 file for your platform.\n\nBuild: {run['html_url']}\n",
            encoding="utf-8",
        )
        args = [
            "gh", "release", "create", tag, "--repo", repo, "--target", commit,
            "--title", f"Nimote Connect {version}", "--notes-file", str(notes_file),
            "--latest" if mark_latest else "--latest=false",
        ]
        if match[1]:
            args.append("--prerelease")
        subprocess.run([*args, *map(str, assets)], check=True)


if __name__ == "__main__":
    try:
        main()
    except (OSError, KeyError, ValueError, subprocess.CalledProcessError) as error:
        sys.exit(str(error))
