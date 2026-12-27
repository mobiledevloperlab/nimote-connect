"""Build with the reviewed, opt-in magicsock patch in a private module copy."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile


def run(command, cwd=None):
    return subprocess.run(command, cwd=cwd, check=True)


def prepare(source, dest, patch):
    endpoint = Path('wgengine/magicsock/endpoint.go')
    if hashlib.sha256((source / endpoint).read_bytes()).hexdigest() != 'ef303a992c63d5478dc3b25fb869d07697189d0ecb8c19f9d51af0e639abdd1c':
        raise ValueError('Update and retest the peer-relay patch for this Tailscale source')
    shutil.copytree(source, dest, copy_function=shutil.copyfile)
    (dest / endpoint.parent).chmod(0o755)
    run(['git', 'apply', str(patch.resolve())], dest)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--mobile', action='store_true', help='stage a gomobile binding module')
    parser.add_argument('command', nargs=argparse.REMAINDER)
    args = parser.parse_args()
    command = args.command[1:] if args.command[:1] == ['--'] else args.command
    if not command:
        parser.error('missing build or test command')
    root = Path.cwd()
    module = json.loads(subprocess.check_output(['go', 'list', '-m', '-json', 'tailscale.com']))
    if module.get('Replace'):
        raise ValueError('unexpected existing Tailscale replacement')
    with tempfile.TemporaryDirectory(prefix='nimote-relay-build-') as tmp:
        stage = Path(tmp)
        dep = stage / 'tailscale'
        prepare(Path(module['Dir']), dep, Path(__file__).with_name('peer-relay-fallback.patch'))
        if args.mobile:
            # gomobile generates its own module and imports replacements from the
            # binding module. Keep the source checkout read-only throughout.
            build = stage / 'binding'
            build.mkdir()
            shutil.copytree(root / 'nimotetailcat', build / 'nimotetailcat')
            mod = build / 'go.mod'
        else:
            build = root
            mod = stage / 'build.mod'
        shutil.copyfile(root / 'go.mod', mod)
        shutil.copyfile(root / 'go.sum', mod.with_suffix('.sum'))
        edit = ['go', 'mod', 'edit', '-modfile=' + str(mod)]
        cfg = json.loads(subprocess.check_output(['go', 'mod', 'edit', '-json']))
        for entry in cfg.get('Replace') or []:
            old, new = entry['Old'], entry['New']
            if not new.get('Version') and not os.path.isabs(new['Path']):
                path = old['Path'] + ('@' + old['Version'] if old.get('Version') else '')
                edit.append('-replace=' + path + '=' + str((root / new['Path']).resolve()))
        run([*edit, '-replace=tailscale.com=' + str(dep)])
        if not args.mobile:
            if Path(command[0]).name != 'go' or command[1:2] not in (['test'], ['build']):
                parser.error('expected go test or go build')
            command.insert(2, '-modfile=' + str(mod))
        run(command, build)


if __name__ == '__main__':
    main()
