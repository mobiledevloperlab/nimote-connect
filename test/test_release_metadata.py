"""Check that release versions, documentation, and Host pins stay in sync."""

import re
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
VERSION = re.compile(r"^(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)$")


def read(relative):
    return (ROOT / relative).read_text(encoding="utf-8")


class ReleaseMetadataTests(unittest.TestCase):
    def test_release_version_and_documentation_match(self):
        version = read("internal/buildinfo/release-version.txt").strip()
        host_version = read("config/host-release-version.txt").strip()
        self.assertRegex(version, VERSION)
        self.assertRegex(host_version, VERSION)

        notes_path = ROOT / "docs" / "releases" / f"v{version}.md"
        self.assertTrue(notes_path.is_file(), f"Missing release notes: {notes_path.relative_to(ROOT)}")
        notes = notes_path.read_text(encoding="utf-8")
        self.assertIn(f"Nimote Connect v{version}", notes)
        self.assertIn("## English", notes)
        self.assertIn("## 简体中文", notes)

        for filename in ("README.md", "README.zh-CN.md", "docs/status.md", "docs/status.en.md"):
            text = read(filename)
            with self.subTest(filename=filename):
                self.assertIn(f"Nimote Connect {version}", text)
                self.assertIn(f"NimoteHost {host_version}", text)

        for filename in ("docs/README.md", "docs/README.en.md"):
            with self.subTest(filename=filename):
                self.assertIn(f"releases/v{version}.md", read(filename))

    def test_host_release_pin_matches_go_module_revision(self):
        revision = read("config/host-source-revision.txt").strip()
        self.assertRegex(revision, r"^[0-9a-f]{40}$")
        gomod = read("go.mod")
        versions = re.findall(r"(?m)^\s*github\.com/mobiledevloperlab/nimotehost\s+(\S+)$", gomod)
        self.assertEqual(len(versions), 1, "Expected one pinned NimoteHost module in go.mod")
        self.assertTrue(
            versions[0].endswith(f"-{revision[:12]}"),
            f"go.mod pins NimoteHost {versions[0]}, not revision {revision}",
        )
        self.assertNotRegex(
            gomod,
            r"(?m)^\s*replace\s+github\.com/mobiledevloperlab/nimotehost(?:\s|$)",
            "Release packaging does not allow replacing the pinned NimoteHost module",
        )


if __name__ == "__main__":
    unittest.main()
