"""Verify the release publisher's build provenance and archive checks."""

import hashlib
import runpy
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
PUBLISH = runpy.run_path(str(ROOT / ".github/publish-release.py"))


class ReleasePublisherTests(unittest.TestCase):
    def test_only_successful_default_branch_builds_are_publishable(self):
        repo = "mobiledevloperlab/nimote-connect"
        branch = "master"
        run = {
            "path": ".github/workflows/ci.yml",
            "head_repository": {"full_name": repo},
            "head_branch": branch,
            "event": "push",
            "conclusion": "success",
            "head_sha": "a" * 40,
        }
        self.assertEqual(PUBLISH["verify_run"](run, repo, branch), run["head_sha"])
        for field, value in (
            ("path", ".github/workflows/publish-release.yml"),
            ("head_repository", {"full_name": "fork/nimote-connect"}),
            ("head_branch", "feature"),
            ("event", "pull_request"),
            ("conclusion", None),
        ):
            with self.subTest(field=field), self.assertRaises(ValueError):
                PUBLISH["verify_run"]({**run, field: value}, repo, branch)

    def test_archive_set_and_checksums_must_match_selected_version(self):
        version = "1.2.4"
        archives = list(PUBLISH["expected_archives"](version))
        self.assertEqual(len(archives), 12)
        self.assertIn("nimote-connect-commercial-1.2.4-windows-amd64.zip", archives)
        self.assertIn("nimote-connect-commercial-1.2.4-windows-arm64.zip", archives)
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            for name in archives:
                content = name.encode()
                (root / name).write_bytes(content)
                (root / (name + ".sha256")).write_text(
                    f"{hashlib.sha256(content).hexdigest()}  {name}\n", encoding="utf-8"
                )
            self.assertEqual(len(PUBLISH["verify_assets"](root, version)), 24)
            with self.assertRaisesRegex(ValueError, "Build assets do not match"):
                PUBLISH["verify_assets"](root, "1.2.5")
            (root / archives[0]).write_bytes(b"modified")
            with self.assertRaisesRegex(ValueError, "SHA-256"):
                PUBLISH["verify_assets"](root, version)

    def test_release_requires_matching_source_version_and_notes(self):
        self.assertEqual(PUBLISH["verify_source_version"]("1.2.4", "1.2.4\n"), "1.2.4")
        self.assertEqual(PUBLISH["verify_source_version"]("1.2.4-rc.1", "1.2.4"), "1.2.4")
        for version, source in (("1.2.5", "1.2.4"), ("1.2.4", "1.2.5")):
            with self.subTest(version=version, source=source), self.assertRaisesRegex(ValueError, "release-version.txt"):
                PUBLISH["verify_source_version"](version, source)

        notes = "# Nimote Connect v1.2.4 Release Notes\n"
        self.assertEqual(PUBLISH["verify_release_notes"](notes, "1.2.4"), notes)
        for bad in ("", "   \n", "# Something else\n"):
            with self.subTest(notes=bad), self.assertRaises(ValueError):
                PUBLISH["verify_release_notes"](bad, "1.2.4")

    def test_stable_release_dispatches_site_refresh_when_configured(self):
        calls = []
        def run(*args, **kwargs):
            calls.append((args, kwargs))
        self.assertFalse(PUBLISH["notify_site"]("v1.2.4", "", run=run))
        self.assertEqual(calls, [])
        self.assertTrue(PUBLISH["notify_site"]("v1.2.4", "site-token", run=run))
        self.assertEqual(len(calls), 1)
        args, kwargs = calls[0]
        self.assertEqual(args[0][:4], ["gh", "api", "repos/mobiledevloperlab/nimotecode/dispatches", "--input"])
        self.assertIn('"event_type": "nimote-connect-release"', kwargs["input"])
        self.assertIn('"tag": "v1.2.4"', kwargs["input"])
        self.assertEqual(kwargs["env"]["GH_TOKEN"], "site-token")
