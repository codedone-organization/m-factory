import importlib.util
import io
import os
from pathlib import Path
import shutil
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parent.parent
spec = importlib.util.spec_from_file_location('setup_ai_factory', ROOT / 'scripts/setup-ai-factory.py')
setup = importlib.util.module_from_spec(spec)
spec.loader.exec_module(setup)


class SetupTest(unittest.TestCase):
    def test_initial_setup_and_reuse(self):
        for forge in ('github', 'gitea'):
            with self.subTest(forge=forge), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp) / 'm-factory'
                (root / 'bin').mkdir(parents=True)
                (root / 'bin/m-factory').symlink_to(ROOT / 'bin/m-factory')
                (root / 'controlplane' / 'templates').mkdir(parents=True)
                shutil.copytree(ROOT / 'controlplane/templates/ai-factory', root / 'controlplane/templates/ai-factory')
                dest = (Path(tmp) / 'custom directory').resolve()
                answers = [str(dest), forge]
                if forge == 'gitea':
                    answers += ['http://localhost:3000']
                answers += ['runner', 'acme/repo', 'нет']
                with patch.object(setup, 'ROOT', root), patch.object(setup, 'DEFAULT', Path(tmp) / 'none'), \
                     patch.object(setup, 'POINTER', root / '.m-factory/ai-factory-path'), \
                     patch.object(setup, 'prompt', side_effect=answers), \
                     patch.object(setup, 'secret', side_effect=['bot-secret', 'merge-secret']), \
                     patch.object(setup.sys.stdin, 'isatty', return_value=True):
                    self.assertEqual(setup.setup(), dest)
                    self.assertEqual(setup.setup(), dest)
                self.assertIn(f'{forge}:', (dest / 'config.yaml').read_text())
                self.assertTrue((dest / '.m-factory/runner.token').is_file())
                self.assertEqual(os.stat(dest / '.m-factory/operator.token').st_mode & 0o777, 0o600)
                self.assertEqual(os.stat(dest / '.m-factory/gitea-credentials.env').st_mode & 0o777, 0o600)
                self.assertNotIn('secret', (dest / 'config.yaml').read_text())
                self.assertTrue((dest / 'factory/agents/architect-plan.md').is_file())

    def test_refuses_nonempty_target(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / 'occupied').mkdir()
            (root / 'occupied/important').write_text('keep')
            with patch.object(setup, 'DEFAULT', root / 'absent'), patch.object(setup, 'POINTER', root / 'pointer'), \
                 patch.object(setup, 'prompt', return_value=str(root / 'occupied')), \
                 patch.object(setup.sys.stdin, 'isatty', return_value=True):
                with self.assertRaises(ValueError):
                    setup.setup()
            self.assertEqual((root / 'occupied/important').read_text(), 'keep')
