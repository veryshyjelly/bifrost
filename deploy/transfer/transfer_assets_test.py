import contextlib
import importlib.util
import io
import os
import subprocess
from unittest import mock
from pathlib import Path
import tempfile
import unittest

spec = importlib.util.spec_from_file_location('asset_transfer', Path(__file__).with_name('transfer-assets.py'))
transfer = importlib.util.module_from_spec(spec)
spec.loader.exec_module(transfer)


class TransferTest(unittest.TestCase):
    def test_roundtrip_and_refuse_existing_destination(self):
        with tempfile.TemporaryDirectory() as folder, contextlib.redirect_stdout(io.StringIO()):
            root = Path(folder)
            source = root/'source'
            source.mkdir()
            (source/'nested').mkdir()
            (source/'nested/content').write_bytes(b'frozen state')
            (source/'link').symlink_to('nested/content')
            output = root/'checkpoint'
            transfer.pack('openwa-data', source, output)
            archive, manifest = output/'openwa-data.tar.gz', output/'openwa-data.manifest.json'
            destination = root/'restored'
            transfer.restore('openwa-data', archive, manifest, destination)
            self.assertEqual((destination/'nested/content').read_bytes(), b'frozen state')
            self.assertEqual((destination/'link').readlink(), Path('nested/content'))
            with self.assertRaises(ValueError):
                transfer.restore('openwa-data', archive, manifest, destination)

    def test_unreadable_subtree_cannot_be_certified_empty(self):
        with tempfile.TemporaryDirectory() as folder:
            source = Path(folder)/'source'
            nested = source/'nested'
            nested.mkdir(parents=True)
            (nested/'session').write_bytes(b'paired')
            output = Path(folder)/'checkpoint'
            scandir = os.scandir

            def deny_nested(path):
                if Path(path) == nested:
                    raise PermissionError('unreadable')
                return scandir(path)

            with mock.patch('os.scandir', deny_nested), self.assertRaises(PermissionError):
                transfer.pack('openwa-data', source, output)
            self.assertEqual(list(output.iterdir()), [])

    def test_restore_refuses_busy_claims_before_copying(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            for role in transfer.ROLES:
                for suffix in ('.tar.gz', '.manifest.json'):
                    (root/(role+suffix)).write_bytes(b'fixture')
            kubectl = root/'kubectl'
            kubectl.write_text("""#!/bin/sh
case "$3 $4" in
    'get deployment') ;;
    'get pods')
        echo 'postgres-xyz postgres-data'
        if test -e created; then
            echo 'bifrost-restore bridge-media'
            echo 'later-writer redis-data'
        else
            echo "terminating-pod $CLAIM"
        fi ;;
    'create -f') touch created ;;
    'wait '*) ;;
    *) touch unexpected; exit 1 ;;
esac
""")
            kubectl.chmod(0o700)
            for claim in ('bridge-media', 'openwa-data', 'telegram-data', 'redis-data', 'unrelated'):
                env = dict(os.environ, PATH=folder+os.pathsep+os.environ['PATH'], CLAIM=claim)
                result = subprocess.run(['sh', Path(__file__).resolve().with_name('restore-volumes.sh'),
                                         'fixture', folder], env=env, cwd=root, capture_output=True, text=True)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn('Refusing restore: pod', result.stderr)
                self.assertEqual((root/'created').exists(), claim == 'unrelated')
                self.assertFalse((root/'unexpected').exists())

    def test_paths_and_token_directory_are_role_scoped(self):
        token_directory = '123456:' + 'a'*32
        self.assertEqual(transfer.safe_name(token_directory+'/state', 'telegram-data'), token_directory+'/state')
        for name, role in [(token_directory+'/state', 'media'), ('../state', 'media'), ('/state', 'media'), ('C:/state', 'telegram-data'), ('file:stream', 'telegram-data')]:
            with self.assertRaises(ValueError):
                transfer.safe_name(name, role)

    def test_archive_digest_checked_before_restore(self):
        with tempfile.TemporaryDirectory() as folder, contextlib.redirect_stdout(io.StringIO()):
            root = Path(folder)
            source = root/'source'
            source.mkdir()
            (source/'content').write_bytes(b'frozen')
            output = root/'checkpoint'
            transfer.pack('media', source, output)
            archive, manifest = output/'media.tar.gz', output/'media.manifest.json'
            archive.write_bytes(archive.read_bytes()+b'damage')
            destination = root/'restored'
            with self.assertRaises(ValueError):
                transfer.restore('media', archive, manifest, destination)
            self.assertFalse(destination.exists())


if __name__ == '__main__':
    unittest.main()
