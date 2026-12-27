"""Check local Markdown links in the maintained documentation trees."""
import pathlib
import re
import unittest
import urllib.parse

ROOT = pathlib.Path(__file__).resolve().parents[1]
SIBLING_REPOS = [ROOT.parent / name for name in ('nimotecode', 'nimotehost')]

class DocumentationTests(unittest.TestCase):
    def test_local_links_exist(self):
        pages = list(ROOT.glob('*.md'))
        for name in ('docs', 'deploy', 'scripts', 'test'):
            pages.extend((ROOT / name).rglob('*.md'))
        for page in pages:
            for target in re.findall(r'\]\(([^)]+)\)', page.read_text(encoding="utf-8")):
                target = target.strip('<>')
                if urllib.parse.urlsplit(target).scheme:
                    continue
                path = urllib.parse.unquote(target.split('#', 1)[0])
                if not path:
                    continue
                destination = (page.parent / path).resolve()
                # Cross-repository review links can also be checked in a multi-repo checkout.
                if any(destination.is_relative_to(repo) and not repo.exists() for repo in SIBLING_REPOS):
                    continue
                with self.subTest(page=str(page.relative_to(ROOT)), target=target):
                    self.assertTrue(destination.exists(), 'Broken local documentation link')

if __name__ == '__main__':
    unittest.main()
