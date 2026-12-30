"""Проверки закрытия BDD-сценариев в шаблоне AI Factory: scripts/factory_review.py и develop.sh.

Разработчик не должен видеть сценарии: ни в рабочей копии, ни в control-каталоге, ни в замечаниях.
"""
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import textwrap
import unittest

ROOT = Path(__file__).resolve().parent.parent
SCRIPTS = ROOT / "controlplane/templates/ai-factory/factory/scripts"
REVIEW = SCRIPTS / "factory_review.py"

LOGIN = """\
# language: ru
Функционал: Вход пользователя

  @REQ-1
  Сценарий: Пользователь входит с верным паролем
    Допустим пользователь зарегистрирован с почтой "ann@example.com"
    Когда пользователь отправляет верный пароль на вход в систему
    Тогда система выдаёт токен доступа и код ответа 200
"""
EXISTING = "# language: ru\nФункционал: Старое поведение\n  Сценарий: Старый сценарий остаётся нетронутым\n    Тогда всё работает\n"
EXISTING_V2 = EXISTING + "  Сценарий: Новый сценарий для старого файла о регистрации\n    Когда пользователь регистрируется заново через форму\n"
STEPS = 'from behave import given, then\n\n@given("пользователь существует")\ndef step_user(context):\n    assert context is not None\n'
REMOVED = "# language: ru\nФункционал: Удаляемое\n  Сценарий: Этот сценарий удаляет задача\n    Тогда ничего\n"


def run(cmd, cwd, env=None, check=True):
    proc = subprocess.run(cmd, cwd=cwd, env=env, capture_output=True, text=True)
    if check and proc.returncode != 0:
        raise AssertionError(f"{cmd} -> {proc.returncode}\n{proc.stdout}\n{proc.stderr}")
    return proc


class Job:
    """Рабочая копия (git) и control-каталог рядом, как у раннера: <root>/workspace и <root>/control."""

    def __init__(self, root: Path):
        self.root = root
        self.work = root / "workspace"
        self.control = root / "control"
        self.control.mkdir(parents=True)
        self.env = {**os.environ, "M_FACTORY_DIR": str(self.control), "M_FACTORY_BASE_REF": "main",
                    "GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t",
                    "PATH": f"{SCRIPTS}:{root / 'bin'}:{os.environ['PATH']}"}
        self.work.mkdir()
        self.git("init", "-q", "-b", "main")
        self.write("src/app.py", "def login():\n    return None\n")
        self.write("features/existing.feature", EXISTING)
        self.write("features/removed.feature", REMOVED)
        self.write("features/steps/old_steps.py", STEPS)
        self.write("pom.xml", "<project></project>\n")
        self.git("add", "-A")
        self.git("commit", "-q", "-m", "base")
        self.git("switch", "-q", "-c", "job")

    def git(self, *args, check=True):
        return run(["git", *args], self.work, self.env, check)

    def write(self, rel, text, base=None):
        path = (base or self.work) / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text, encoding="utf-8")

    def review(self, *args, check=True):
        return run([str(REVIEW), *args], self.work, self.env, check)

    def features(self):
        """Все *.feature рабочей копии, которые не лежат в .git."""
        return sorted(p.relative_to(self.work).as_posix() for p in self.work.rglob("*.feature") if ".git" not in p.parts)

    def control_files(self):
        return sorted(p.name for p in self.control.iterdir())

    def status(self):
        return self.git("status", "--porcelain", "--untracked-files=all").stdout.strip()

    def spec(self):
        """Результат шага spec: BDD-агент написал сценарии в рабочей копии, шаг их забрал."""
        self.write("features/login.feature", LOGIN)
        self.write("features/existing.feature", EXISTING_V2)
        (self.work / "features/removed.feature").unlink()
        self.write("requirements.md", "REQ-1 вход", base=self.control)
        self.write("bdd-summary.md", "REQ-1 — Пользователь входит с верным паролем", base=self.control)
        self.review("spec-check")
        self.review("bdd-pack")
        self.review("bdd-lock")
        self.review("review-md")

    def pass_gate(self):
        """Новый запуск после gate: чистая рабочая копия и только файлы, которые gate переносит."""
        kept = ["bdd-checksum", "requirements.md", "acceptance-criteria.md", "bdd-summary.md", "bdd-review.md", "bdd-layout.json",
                *[f"bdd-bundle-{i}.b64" for i in range(1, 9)]]
        after = Job.__new__(Job)
        Job.gates = getattr(Job, "gates", 0) + 1
        after.root = self.root.parent / f"{self.root.name}-after-gate-{Job.gates}"
        after.work, after.control = after.root / "workspace", after.root / "control"
        after.control.mkdir(parents=True)
        shutil.copytree(self.work, after.work)
        after.env = {**self.env, "M_FACTORY_DIR": str(after.control)}
        for name in kept:
            if (self.control / name).is_file():
                shutil.copy2(self.control / name, after.control / name)
        return after


class FactoryReviewTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.job = Job(Path(self.tmp.name) / "run")

    def test_spec_moves_scenarios_out_of_the_working_copy(self):
        job = self.job
        job.spec()
        self.assertEqual(job.status(), "")
        self.assertNotIn("features/login.feature", job.features())
        self.assertEqual(job.git("diff", "main", "--stat").stdout.strip(), "")
        self.assertEqual(job.features(), ["features/existing.feature", "features/removed.feature"])
        self.assertEqual((job.control / "bdd/features/login.feature").read_text(), LOGIN)
        self.assertEqual((job.control / "bdd/.deleted").read_text().strip(), "features/removed.feature")
        review = (job.control / "bdd-review.md").read_text()
        self.assertIn("Пользователь входит с верным паролем", review)
        self.assertIn("Удалён файл features/removed.feature", review)
        self.assertRegex((job.control / "bdd-checksum").read_text().strip(), r"^[0-9a-f]{64}$")
        self.assertTrue((job.control / "bdd-bundle-1.b64").is_file())

    def test_spec_accepts_changes_that_predate_the_current_step(self):
        job = self.job
        job.write("requirements/previous.md", "prior committed requirement\n")
        job.write("features/existing.feature", EXISTING_V2)
        job.git("add", "requirements/previous.md", "features/existing.feature")
        job.git("commit", "-qm", "earlier work")
        job.write("src/app.py", "uncommitted earlier change\n")
        job.write("notes.txt", "untracked earlier change\n")
        job.review("spec-start")
        job.write("features/login.feature", LOGIN)
        job.review("spec-check")
        job.review("bdd-pack")
        self.assertEqual((job.work / "src/app.py").read_text(), "uncommitted earlier change\n")
        self.assertEqual((job.work / "notes.txt").read_text(), "untracked earlier change\n")
        self.assertEqual((job.work / "features/existing.feature").read_text(), EXISTING_V2)
        self.assertEqual((job.control / "bdd/features/login.feature").read_text(), LOGIN)

    def test_spec_rejects_new_nonfeature_changes_and_new_commits(self):
        job = self.job
        job.write("src/app.py", "before spec\n")
        job.review("spec-start")
        job.write("src/app.py", "changed during spec\n")
        self.assertNotEqual(job.review("spec-check", check=False).returncode, 0)
        job.write("src/app.py", "before spec\n")
        job.git("add", "src/app.py")
        self.assertNotEqual(job.review("spec-check", check=False).returncode, 0)
        job.git("reset", "-q", "HEAD", "--", "src/app.py")
        job.review("spec-check")
        job.write("features/login.feature", LOGIN)
        job.git("add", "features/login.feature")
        job.git("commit", "-qm", "unexpected agent commit")
        self.assertNotEqual(job.review("spec-check", check=False).returncode, 0)
        self.assertNotEqual(job.review("bdd-pack", check=False).returncode, 0)

    def test_bdd_layout_requires_migrated_scenarios_and_preserves_moves(self):
        job = self.job
        layout = {key: f"bdd/{key}" for key in ("features", "steps", "support", "fixtures", "integrations", "config")}
        layout["readme"] = "bdd/README.md"
        job.write("bdd-layout.json", json.dumps(layout), base=job.control)
        job.review("bdd-layout")
        self.assertNotEqual(job.review("bdd-layout-check", check=False).returncode, 0)
        for name in ("existing.feature", "removed.feature"):
            old = job.work / "features" / name
            job.write(f"bdd/features/{name}", old.read_text())
            old.unlink()
        job.review("bdd-layout-check")
        job.review("spec-check")
        job.review("bdd-pack")
        job.review("bdd-lock")
        after = job.pass_gate()
        self.assertEqual(json.loads((after.control / "bdd-layout.json").read_text()), layout)
        after.review("bdd-resume")
        after.review("bdd-expose")
        after.review("bdd-check")
        self.assertEqual((after.work / "bdd/features/existing.feature").read_text(), EXISTING)
        self.assertFalse((after.work / "features/existing.feature").exists())
        after.review("bdd-publish")
        self.assertEqual(after.status(), "")

    def test_bdd_layout_rejects_duplicate_and_unsafe_paths(self):
        layout = {key: f"bdd/{key}" for key in ("features", "steps", "support", "fixtures", "integrations", "config")}
        layout["readme"] = "bdd/README.md"
        for bad in ("bdd/features", "bdd/../outside", "/tmp/outside"):
            layout["steps"] = bad
            self.job.write("bdd-layout.json", json.dumps(layout), base=self.job.control)
            self.assertNotEqual(self.job.review("bdd-layout", check=False).returncode, 0)

    # Структуры BDD-модуля, какие architect-bdd выбирает для разных языков, и файл шагов в каждой.
    LANGUAGE_LAYOUTS = {
        "python": ({"features": "bdd/features", "steps": "bdd/steps", "support": "bdd/support",
                    "fixtures": "bdd/fixtures", "integrations": "bdd/integrations", "config": "bdd/config",
                    "readme": "bdd/README.md"},
                   "bdd/steps/month_steps.py", 'from behave import given\n\n@given("x")\ndef step(context):\n    pass\n'),
        "c": ({"features": "bdd/features", "steps": "bdd/steps", "support": "bdd/support",
               "fixtures": "bdd/fixtures", "integrations": "bdd/integrations", "config": "bdd/CMakeLists.txt",
               "readme": "bdd/README.md"},
              "bdd/steps/month_steps.c", '#include <cucumber-c.h>\nGIVEN("x") { }\n'),
        "rust": ({"features": "bdd/tests/features", "steps": "bdd/tests/steps", "support": "bdd/tests/support",
                  "fixtures": "bdd/tests/fixtures", "integrations": "bdd/tests/integrations", "config": "bdd/Cargo.toml",
                  "readme": "bdd/README.md"},
                 "bdd/tests/steps/month.rs", 'use cucumber::given;\n\n#[given("x")]\nfn step(_w: &mut World) {}\n'),
        "go": ({"features": "bdd/features", "steps": "bdd/steps", "support": "bdd/support",
                "fixtures": "bdd/testdata", "integrations": "bdd/clients", "config": "bdd/config",
                "readme": "bdd/README.md"},
               "bdd/steps/month_test.go", 'package steps\n\nfunc InitializeScenario(ctx *godog.ScenarioContext) {\n\tctx.Step(`^x$`, x)\n}\n'),
        "java": ({"features": "bdd/src/test/resources/features",
                  "steps": "bdd/src/test/java/com/example/bdd/steps",
                  "support": "bdd/src/test/java/com/example/bdd/support",
                  "fixtures": "bdd/src/test/resources/fixtures",
                  "integrations": "bdd/src/test/java/com/example/bdd/integrations",
                  "config": "bdd/src/test/resources/config", "readme": "bdd/README.md"},
                 "bdd/src/test/java/com/example/bdd/steps/MonthSteps.java",
                 'import io.cucumber.java.en.Given;\nclass MonthSteps { @Given("x") void x() {} }\n'),
    }
    IMPL_KEYS = ("steps", "support", "fixtures", "integrations", "config")

    def test_notes_leave_an_assumptions_file_the_project_owns(self):
        job = self.job
        job.write("assumptions.md", "Допущения проекта\n")
        job.git("add", "assumptions.md")
        job.git("commit", "-qm", "project notes")
        job.git("branch", "-f", "main", "HEAD")
        job.review("notes")
        self.assertEqual((job.work / "assumptions.md").read_text(), "Допущения проекта\n")
        self.assertFalse((job.control / "assumptions.md").exists())

    def test_notes_move_a_new_assumptions_file_and_drop_a_symlink(self):
        job = self.job
        job.write("assumptions.md", "- Решение агента.\n")
        job.review("notes")
        self.assertFalse((job.work / "assumptions.md").exists())
        self.assertEqual((job.control / "assumptions.md").read_text(), "- Решение агента.\n")
        secret = Path(self.tmp.name) / "secret"
        secret.write_text("секрет")
        (job.work / "assumptions.md").symlink_to(secret)
        job.review("notes")
        self.assertFalse((job.work / "assumptions.md").is_symlink())
        self.assertNotIn("секрет", (job.control / "assumptions.md").read_text())

    def test_developer_cleanup_keeps_the_assumptions_written_to_the_developer_control_directory(self):
        job = self.job
        job.write("bdd-paths.json", '["features/steps"]', base=job.control)
        job.review("bdd-paths")
        job.review("developer-copy")
        control = Path(job.review("developer-control").stdout.strip())
        (control / "assumptions.md").write_text("- Решение разработчика.\n")
        job.review("developer-cleanup")
        self.assertFalse(control.exists())
        self.assertEqual((job.control / "assumptions.md").read_text(), "- Решение разработчика.\n")

    def test_permission_bits_an_acl_changes_do_not_count_as_developer_edits(self):
        job = self.job
        job.write(".agents/skills/pytest-9-2/SKILL.md", "# pytest\n")
        job.write("run.sh", "#!/bin/sh\n")
        for rel in (".agents/skills/pytest-9-2/SKILL.md", "run.sh", "src/app.py"):
            (job.work / rel).chmod(0o644)
        job.git("add", "-A")
        job.git("commit", "-qm", "skill")
        job.write("bdd-paths.json", '["features/steps"]', base=job.control)
        job.review("bdd-paths")
        copy = Path(job.review("developer-copy").stdout.strip())
        # Так ACL для пользователя разработчика выглядит в правах: маска попадает в групповые биты.
        for path in copy.rglob("*"):
            if path.is_file():
                path.chmod(path.stat().st_mode | 0o060)
        (copy / "src/app.py").write_text("def login():\n    return 'token'\n")
        (copy / "run.sh").chmod(0o775)
        proc = job.review("developer-apply")
        job.review("developer-cleanup")
        self.assertFalse((job.control / "guard.json").exists() and json.loads((job.control / "guard.json").read_text()),
                         proc.stderr)
        self.assertIn("token", (job.work / "src/app.py").read_text())
        self.assertTrue(os.access(job.work / "run.sh", os.X_OK), "бит исполнения — настоящее изменение")

    def test_a_skill_edit_is_still_blocked_and_named_in_the_step_log(self):
        job = self.job
        job.write(".agents/skills/pytest-9-2/SKILL.md", "# pytest\n")
        job.git("add", "-A")
        job.git("commit", "-qm", "skill")
        job.write("bdd-paths.json", '["features/steps"]', base=job.control)
        job.review("bdd-paths")
        copy = Path(job.review("developer-copy").stdout.strip())
        (copy / ".agents/skills/pytest-9-2/SKILL.md").write_text("# ослаблено\n")
        proc = job.review("developer-apply")
        job.review("developer-cleanup")
        self.assertEqual(len(json.loads((job.control / "guard.json").read_text())), 1)
        self.assertIn(".agents/skills/pytest-9-2/SKILL.md", proc.stderr)
        self.assertEqual((job.work / ".agents/skills/pytest-9-2/SKILL.md").read_text(), "# pytest\n")

    def test_plan_derives_bdd_paths_from_the_layout_for_every_language(self):
        for language, (layout, steps_file, steps_text) in self.LANGUAGE_LAYOUTS.items():
            with self.subTest(language=language):
                job = Job(Path(self.tmp.name) / f"layout-{language}")
                job.write(steps_file, steps_text)
                job.git("add", steps_file)
                job.git("commit", "-qm", "existing BDD steps")
                job.write("bdd-layout.json", json.dumps(layout), base=job.control)
                job.review("bdd-layout")
                # Архитектор, как в задаче t_ff76d2b3b66a615c, записал все пути структуры, включая сценарии и README.
                job.write("bdd-paths.json", json.dumps(list(layout.values())), base=job.control)
                job.review("bdd-paths")
                expected = [layout[key] for key in self.IMPL_KEYS if not layout[key].endswith((".toml", ".txt"))]
                self.assertEqual(json.loads((job.control / "bdd-paths.json").read_text()), expected)
                copy = Path(job.review("developer-copy").stdout.strip())
                self.assertFalse((copy / steps_file).exists(), "разработчик не должен видеть реализацию BDD")
                job.review("developer-cleanup")

    def test_plan_writes_bdd_paths_when_the_architect_did_not(self):
        layout = self.LANGUAGE_LAYOUTS["python"][0]
        self.job.write("bdd-layout.json", json.dumps(layout), base=self.job.control)
        self.job.review("bdd-paths")
        self.assertEqual(json.loads((self.job.control / "bdd-paths.json").read_text()),
                         [layout[key] for key in self.IMPL_KEYS])

    def test_plan_replaces_a_symlinked_bdd_paths_without_following_it(self):
        layout = self.LANGUAGE_LAYOUTS["python"][0]
        self.job.write("bdd-layout.json", json.dumps(layout), base=self.job.control)
        outside = Path(self.tmp.name) / "outside.json"
        outside.write_text('["src"]', encoding="utf-8")
        (self.job.control / "bdd-paths.json").symlink_to(outside)
        self.job.review("bdd-paths")
        self.assertEqual(outside.read_text(), '["src"]')
        self.assertFalse((self.job.control / "bdd-paths.json").is_symlink())

    def test_bdd_paths_without_a_layout_still_come_from_the_architect(self):
        self.assertNotEqual(self.job.review("bdd-paths", check=False).returncode, 0)
        self.job.write("bdd-paths.json", '["features/steps"]', base=self.job.control)
        self.assertIn("features/steps", self.job.review("bdd-paths").stdout)

    def test_bdd_layout_allows_scenario_tests_without_direct_framework_imports(self):
        job = self.job
        job.write("bdd/steps/test_scenario.py", "def test_scenario():\n    assert True\n")
        job.git("add", "bdd/steps/test_scenario.py")
        job.git("commit", "-qm", "existing BDD test")
        layout = {key: f"bdd/{key}" for key in ("features", "steps", "support", "fixtures", "integrations", "config")}
        layout["readme"] = "bdd/README.md"
        job.write("bdd-layout.json", json.dumps(layout), base=job.control)
        job.write("bdd-paths.json", json.dumps([layout[key] for key in
                  ("steps", "support", "fixtures", "integrations", "config")]), base=job.control)
        job.review("bdd-paths")
        copy = Path(job.review("developer-copy").stdout.strip())
        self.assertFalse((copy / "bdd/steps/test_scenario.py").exists())
        job.review("developer-cleanup")

    def test_after_the_gate_scenarios_are_hidden_from_everyone_but_the_vault(self):
        job = self.job
        job.spec()
        after = job.pass_gate()
        self.assertEqual(after.features(), ["features/existing.feature", "features/removed.feature"])
        after.review("bdd-resume")
        self.assertEqual(sorted(after.control_files()), ["bdd-checksum", "bdd-commit", "requirements.md"])
        vault = after.root / "bdd-vault"
        self.assertTrue((vault / "bundle.json").is_file())
        self.assertTrue((vault / "bdd-review.md").is_file())
        # Ничто в доступных агенту каталогах не содержит текста сценария.
        for base in (after.work, after.control):
            for path in base.rglob("*"):
                if path.is_file() and ".git" not in path.parts:
                    self.assertNotIn("верный пароль", path.read_text(errors="ignore"), path)
        self.assertEqual(after.status(), "")

    def test_hide_and_expose_follow_the_phases(self):
        after = self._resumed()
        after.review("bdd-expose")
        self.assertEqual((after.work / "features/login.feature").read_text(), LOGIN)
        self.assertEqual((after.work / "features/existing.feature").read_text(), EXISTING_V2)
        self.assertFalse((after.work / "features/removed.feature").exists())
        self.assertIn("верный пароль", (after.control / "bdd-review.md").read_text())
        after.review("bdd-hide")
        self.assertEqual(after.features(), [])
        after.review("bdd-restore", "developer")
        self.assertEqual(after.status(), "")
        self.assertEqual(after.features(), ["features/existing.feature", "features/removed.feature"])
        self.assertEqual((after.work / "features/existing.feature").read_text(), EXISTING)
        self.assertNotIn("bdd-review.md", after.control_files())
        self.assertNotIn("bdd-summary.md", after.control_files())

    def test_developer_copy_excludes_bdd_and_applies_only_allowed_changes(self):
        after = self._resumed()
        after.write("bdd-paths.json", '["features/steps"]', base=after.control)
        after.write("bdd/fixtures/secret.txt", "secret fixture")
        after.write(".agents/skills/demo/SKILL.md", "original skill")
        after.write("src/remove.py", "remove me")
        after.write("private-report.md", "secret", base=after.control)
        after.review("bdd-hide")
        copy = Path(after.review("developer-copy").stdout.strip())
        control = Path(after.review("developer-control").stdout.strip())
        self.assertFalse((control / "private-report.md").exists())
        (control / "usage.json").write_text('{"tokens": 42}')
        self.assertFalse((copy / ".git").exists())
        self.assertFalse((copy / "bdd").exists())
        self.assertFalse((copy / "features/steps/old_steps.py").exists())
        self.assertFalse(list(copy.rglob("*.feature")))
        self.assertEqual((copy / ".agents/skills/demo/SKILL.md").read_text(), "original skill")
        (copy / "src/app.py").write_text("changed\n")
        (copy / "src/remove.py").unlink()
        (copy / "src/new.py").write_text("new\n")
        (copy / ".agents/skills/demo/SKILL.md").write_text("altered")
        (copy / "features/steps").mkdir(parents=True, exist_ok=True)
        (copy / "features/steps/old_steps.py").write_text("altered")
        after.review("developer-apply")
        self.assertEqual((after.work / "src/app.py").read_text(), "changed\n")
        self.assertFalse((after.work / "src/remove.py").exists())
        self.assertEqual((after.work / "src/new.py").read_text(), "new\n")
        self.assertEqual((after.work / "features/steps/old_steps.py").read_text(), STEPS)
        self.assertEqual((after.work / ".agents/skills/demo/SKILL.md").read_text(), "original skill")
        after.review("developer-cleanup")
        self.assertFalse(copy.exists())
        self.assertFalse(control.exists())
        self.assertEqual(json.loads((after.control / "usage.json").read_text()), {"tokens": 42})
        after.review("bdd-restore", "developer")

    def test_developer_copy_does_not_transfer_gitignored_build_outputs(self):
        after = self._resumed()
        after.write(".gitignore", "target/\nbuild/\n")
        after.write("target/tracked.rs", "before\n")
        after.git("add", ".gitignore")
        after.git("add", "-f", "target/tracked.rs")
        after.git("commit", "-qm", "tracked fixture")
        after.write("bdd-paths.json", '["features/steps"]', base=after.control)
        copy = Path(after.review("developer-copy").stdout.strip())
        (copy / "target/tracked.rs").write_text("after\n")
        (copy / "target/debug").mkdir(parents=True)
        (copy / "target/debug/object.o").write_bytes(b"object")
        (copy / "target/debug/link").symlink_to("/nonexistent")
        (copy / "build/classes").mkdir(parents=True)
        (copy / "build/classes/Example.class").write_bytes(b"class")
        (copy / "src/app.py").write_text("updated\n")
        after.review("developer-apply")
        self.assertEqual((after.work / "target/tracked.rs").read_text(), "after\n")
        self.assertFalse((after.work / "target/debug").exists())
        self.assertFalse((after.work / "build").exists())
        self.assertEqual((after.work / "src/app.py").read_text(), "updated\n")
        self.assertFalse((after.control / "guard.json").exists())
        after.review("developer-cleanup")

    def test_developer_copy_uses_updated_gitignore_rules(self):
        after = self._resumed()
        after.write(".gitignore", "old-build/\n")
        after.git("add", ".gitignore")
        after.git("commit", "-qm", "original ignore rules")
        after.write("bdd-paths.json", '["features/steps"]', base=after.control)
        copy = Path(after.review("developer-copy").stdout.strip())
        (copy / ".gitignore").write_text("new-build/\n")
        (copy / "new-build").mkdir()
        (copy / "new-build/result.o").write_bytes(b"object")
        (copy / "old-build").mkdir()
        (copy / "old-build/source.c").write_text("source\n")
        (copy / "nested/out").mkdir(parents=True)
        (copy / "nested/.gitignore").write_text("out/\n")
        (copy / "nested/out/cache.o").write_bytes(b"object")
        after.review("developer-apply")
        self.assertFalse((after.work / "new-build").exists())
        self.assertEqual((after.work / "old-build/source.c").read_text(), "source\n")
        self.assertEqual((after.work / ".gitignore").read_text(), "new-build/\n")
        self.assertEqual((after.work / "nested/.gitignore").read_text(), "out/\n")
        self.assertFalse((after.work / "nested/out").exists())
        after.review("developer-cleanup")

    def test_tampering_after_approval_fails_the_step(self):
        job = self.job
        job.spec()
        chunk = job.control / "bdd-bundle-1.b64"
        after = job.pass_gate()
        (after.control / "bdd-bundle-1.b64").write_text(chunk.read_text()[:-8] + "AAAAAAAA")
        self.assertNotEqual(after.review("bdd-resume", check=False).returncode, 0)
        resumed = self._resumed()
        bundle = resumed.root / "bdd-vault/bundle.json"
        data = json.loads(bundle.read_text())
        data["files"]["features/login.feature"] += "\n    И что-то лишнее"
        bundle.write_text(json.dumps(data, ensure_ascii=False))
        resumed.write("implementation-plan.md", "REQ-1\n", base=resumed.control)
        for command in ("bdd-hide", "bdd-expose", "bdd-check", "plan-check"):
            proc = resumed.review(command, check=False)
            self.assertNotEqual(proc.returncode, 0, command)
            self.assertIn("отличаются от утверждённых", proc.stderr)

    def test_scenarios_changed_by_agents_are_returned(self):
        after = self._resumed()
        after.write("features/sneaky.feature", "Функционал: Лишний\n")
        after.write("features/existing.feature", "испорчено")
        after.review("bdd-restore", "developer")
        self.assertEqual(after.status(), "")
        guard = json.loads((after.control / "guard.json").read_text())
        self.assertEqual(len(guard), 1)
        self.assertNotIn(".feature", json.dumps(guard, ensure_ascii=False))
        self.assertEqual(guard[0]["file"], "")
        (after.control / "guard.json").unlink()

        after.review("bdd-expose")
        after.write("features/login.feature", "подменено")
        after.write("features/extra.feature", "Функционал: Лишний QA\n")
        (after.work / "features/existing.feature").unlink()
        after.review("bdd-restore", "qa")
        self.assertEqual((after.work / "features/login.feature").read_text(), LOGIN)
        self.assertEqual((after.work / "features/existing.feature").read_text(), EXISTING_V2)
        self.assertFalse((after.work / "features/extra.feature").exists())
        self.assertEqual(len(json.loads((after.control / "guard.json").read_text())), 1)
        after.review("bdd-check")
        after.write("features/login.feature", "ещё раз подменено")
        self.assertNotEqual(after.review("bdd-check", check=False).returncode, 0)

    def test_the_developer_may_not_change_the_bdd_implementation(self):
        after = self._resumed()
        after.write("bdd-paths.json", '["features/support"]', base=after.control)
        after.write("features/steps/old_steps.py", "# шаги удалены\n")
        after.write("features/support/world.py", "WORLD = {}\n")
        after.write("src/new_steps.js", "const { Given } = require('@cucumber/cucumber');\nGiven('шаг', () => {});\n")
        after.write("src/LoginSteps.java", "import io.cucumber.java.ru.Допустим;\nclass LoginSteps { @Допустим(\"x\") void x() {} }\n")
        # Разработчик подключает BDD-библиотеку для QA и пишет property-тесты на hypothesis: это его работа.
        after.write("pom.xml", "<project><groupId>io.cucumber</groupId></project>\n")
        after.write("src/app.py", "from hypothesis import given, strategies as st\n\n@given(st.integers())\ndef test_login(n):\n    assert n == n\n")
        # Обычные тестовые фреймворки со словами Given/When/Then и пример в документации — тоже его работа.
        after.write("src/app_test.go", 'package app\n\nvar _ = Describe("login", func() {\n\tWhen("empty", func() {})\n})\n')
        after.write("src/LoginSpec.kt", 'class LoginSpec : BehaviorSpec({ Given("a") { When("b") { Then("c") {} } } })\n')
        after.write("README.md", "Пример:\n\n```python\nfrom behave import given\n```\n")
        after.review("bdd-restore", "developer")
        self.assertEqual((after.work / "features/steps/old_steps.py").read_text(), STEPS)
        for gone in ("features/support/world.py", "src/new_steps.js", "src/LoginSteps.java"):
            self.assertFalse((after.work / gone).exists(), gone)
        self.assertIn("io.cucumber", (after.work / "pom.xml").read_text())
        self.assertIn("hypothesis", (after.work / "src/app.py").read_text())
        self.assertEqual(sorted(line.split()[-1] for line in after.status().splitlines()),
                         ["README.md", "pom.xml", "src/LoginSpec.kt", "src/app.py", "src/app_test.go"])
        guard = json.loads((after.control / "guard.json").read_text())
        self.assertEqual(len(guard), 1)
        # Разработчик видит, какие файлы шагов вернули, иначе повторял бы ту же правку.
        for path in ("features/steps/old_steps.py", "features/support/world.py", "src/new_steps.js", "src/LoginSteps.java"):
            self.assertIn(path, guard[0]["file"])
        self.assertNotIn("верный пароль", json.dumps(guard, ensure_ascii=False))

    def test_removing_bdd_paths_from_the_control_directory_does_not_lift_the_protection(self):
        after = self._resumed()
        after.write("bdd-paths.json", '["src/acceptance"]', base=after.control)
        after.review("bdd-paths")
        (after.control / "bdd-paths.json").unlink()
        after.write("src/acceptance/world.py", "WORLD = {}\n")
        after.review("bdd-restore", "developer")
        self.assertFalse((after.work / "src/acceptance/world.py").exists())

    def test_qa_may_change_the_bdd_implementation_but_not_weaken_it(self):
        after = self._resumed()
        after.write("bdd-paths.json", '["features/steps"]', base=after.control)
        after.review("bdd-expose")
        after.write("features/steps/old_steps.py", STEPS + '\n@then("ещё шаг")\ndef step_more(context):\n    assert True\n')
        after.review("bdd-restore", "qa")
        self.assertFalse((after.control / "guard.json").exists())
        after.review("bdd-hide")
        after.git("checkout", "HEAD", "--", "features/existing.feature", "features/removed.feature")
        after.git("commit", "-qam", "qa")
        after.review("guard")
        guard = after.control / "guard.json"
        self.assertEqual(json.loads(guard.read_text()) if guard.exists() else [], [])
        after.write("features/steps/old_steps.py", STEPS.replace("    assert context is not None\n", "    pass\n"))
        after.git("commit", "-qam", "weaken")
        after.review("guard")
        guard = json.loads((after.control / "guard.json").read_text())
        self.assertEqual([g["file"] for g in guard], ["features/steps/old_steps.py"])
        self.assertIn("assert", guard[0]["description"])

    def guard_after(self, after, message):
        after.git("add", "-A")
        after.git("commit", "-qm", message)
        (after.control / "guard.json").unlink(missing_ok=True)
        after.review("guard")
        path = after.control / "guard.json"
        return json.loads(path.read_text()) if path.exists() else []

    def test_qa_may_move_and_split_step_files_without_weakening_them(self):
        after = self._resumed()
        after.write("bdd-paths.json", '["features/steps"]', base=after.control)
        # Перенос файла шагов в подкаталог — не удаление.
        (after.work / "features/steps/login").mkdir()
        after.git("mv", "features/steps/old_steps.py", "features/steps/login/old_steps.py")
        self.assertEqual(self.guard_after(after, "move"), [])
        # Разделение на два файла с теми же проверками — тоже.
        more = STEPS + '\n@then("ещё шаг")\ndef step_more(context):\n    assert context.ok\n'
        after.write("features/steps/login/old_steps.py", more)
        after.git("commit", "-qam", "more")
        (after.control / "bdd-commit").write_text(after.git("rev-parse", "HEAD").stdout)
        (after.work / "features/steps/login/old_steps.py").unlink()
        after.write("features/steps/user_steps.py", STEPS)
        after.write("features/steps/more_steps.py", 'from behave import then\n\n@then("ещё шаг")\ndef step_more(context):\n    assert context.ok\n')
        self.assertEqual(self.guard_after(after, "split"), [])

    def test_qa_may_not_weaken_steps_while_moving_them(self):
        after = self._resumed()
        after.write("bdd-paths.json", '["features/steps"]', base=after.control)
        (after.work / "features/steps/login").mkdir()
        after.git("mv", "features/steps/old_steps.py", "features/steps/login/old_steps.py")
        after.write("features/steps/login/old_steps.py", STEPS.replace("    assert context is not None\n", "    pass\n"))
        guard = self.guard_after(after, "move and weaken")
        self.assertEqual([g["file"] for g in guard], ["features/steps/old_steps.py -> features/steps/login/old_steps.py"])
        self.assertIn("assert", guard[0]["description"])

    def test_qa_may_not_drop_a_step_file_and_its_checks(self):
        after = self._resumed()
        after.write("bdd-paths.json", '["features/steps"]', base=after.control)
        (after.work / "features/steps/old_steps.py").unlink()
        after.write("features/steps/other_steps.py", 'from behave import then\n\n@then("другой")\ndef step_other(context):\n    pass\n')
        guard = self.guard_after(after, "drop")
        self.assertEqual([g["file"] for g in guard], ["features/steps/old_steps.py"])
        self.assertIn("1 -> 0", guard[0]["description"])

    def test_a_renamed_unit_test_is_compared_with_its_old_version(self):
        after = self._resumed()
        after.write("tests/test_login.py", "def test_login():\n    assert login()\n\ndef test_logout():\n    assert logout()\n")
        after.git("add", "-A")
        after.git("commit", "-qm", "unit")
        (after.control / "bdd-commit").write_text(after.git("rev-parse", "HEAD").stdout)
        after.git("mv", "tests/test_login.py", "tests/test_auth.py")
        self.assertEqual(self.guard_after(after, "rename"), [])
        after.write("tests/test_auth.py", "def test_login():\n    assert login()\n\ndef test_logout():\n    pass\n")
        after.git("mv", "tests/test_auth.py", "tests/test_session.py")
        guard = self.guard_after(after, "rename and weaken")
        self.assertEqual([g["file"] for g in guard], ["tests/test_login.py -> tests/test_session.py"])

    def test_renaming_a_test_so_the_runner_skips_it_counts_as_deleting_it(self):
        after = self._resumed()
        after.write("tests/test_login.py", "def test_login():\n    assert login()\n")
        after.git("add", "-A")
        after.git("commit", "-qm", "unit")
        (after.control / "bdd-commit").write_text(after.git("rev-parse", "HEAD").stdout)
        after.git("mv", "tests/test_login.py", "tests/login_helpers.py")
        guard = self.guard_after(after, "hide the test")
        self.assertEqual([g["file"] for g in guard], ["tests/test_login.py -> tests/login_helpers.py"])
        self.assertIn("Удалён файл тестов", guard[0]["description"])

    def test_qa_may_not_drop_a_bdd_test_case_or_pad_checks_elsewhere(self):
        after = self._resumed()
        after.write("bdd-paths.json", '["features/steps"]', base=after.control)
        bdd = ('from pytest_bdd import scenario\n\n@scenario("login.feature", "Вход")\ndef test_login():\n    pass\n\n'
               '@scenario("login.feature", "Выход")\ndef test_logout():\n    assert logout()\n')
        after.write("features/steps/test_scenarios.py", bdd)
        after.git("add", "-A")
        after.git("commit", "-qm", "bdd")
        (after.control / "bdd-commit").write_text(after.git("rev-parse", "HEAD").stdout)
        # Тест-кейс сценария убран, проверки не тронуты: сценарий просто перестал бы запускаться.
        after.write("features/steps/test_scenarios.py", bdd.split("\n\n@scenario(\"login.feature\", \"Выход\")")[0] + "\n")
        after.write("features/steps/pad.py", "assert True\n# assert x\nassert 1\n")
        guard = self.guard_after(after, "drop a case")
        self.assertEqual(len(guard), 2, guard)
        self.assertTrue(all(g["file"] == "features/steps/test_scenarios.py" for g in guard), guard)
        self.assertIn("тест-кейсов", " ".join(g["description"] for g in guard))
        self.assertIn("проверок", " ".join(g["description"] for g in guard))

    def test_the_architect_names_dedicated_bdd_directories(self):
        after = self._resumed()
        self.assertNotEqual(after.review("bdd-paths", check=False).returncode, 0)
        after.write("tests/unit/test_app.py", "def test_app():\n    assert True\n")
        after.git("add", "-A")
        after.git("commit", "-qm", "unit tests")
        for bad in ('[]', '"features/steps"', '["tests"]', '["src/"]', '["."]', '["pom.xml"]', '["../x"]',
                    '["./features/steps"]', '["features//steps"]', '["tests/unit"]',
                    '["features/login.feature"]', '[".agents/skills/x"]', 'не json'):
            after.write("bdd-paths.json", bad, base=after.control)
            proc = after.review("bdd-paths", check=False)
            self.assertNotEqual(proc.returncode, 0, bad)
        after.write("bdd-paths.json", '["features/steps/", "tests/bdd"]', base=after.control)
        self.assertIn("features/steps, tests/bdd", after.review("bdd-paths").stdout)

    def test_staged_scenarios_are_not_committed_with_an_attempt(self):
        after = self._resumed()
        after.review("bdd-expose")
        after.git("add", "-A")
        after.review("bdd-restore", "qa")
        self.assertEqual(after.git("diff", "--cached", "--name-only").stdout.strip(), "")

    def test_publish_commits_scenarios_in_a_separate_commit(self):
        after = self._resumed()
        after.write("src/impl.py", "x = 1\n")
        after.git("add", "-A")
        after.git("commit", "-q", "-m", "attempt")
        after.review("bdd-expose")
        after.review("bdd-check")
        after.review("bdd-publish")
        self.assertEqual(after.status(), "")
        self.assertEqual(after.git("log", "-1", "--format=%s").stdout.strip(), "test(bdd): утверждённые сценарии")
        changed = after.git("show", "--name-only", "--format=", "HEAD").stdout.split()
        self.assertEqual(sorted(changed), ["features/existing.feature", "features/login.feature", "features/removed.feature"])
        self.assertEqual(after.git("show", "--name-only", "--format=", "HEAD~1").stdout.split(), ["src/impl.py"])
        self.assertNotIn("bdd-review.md", after.control_files())

    def test_large_scenarios_pass_the_gate_in_several_files(self):
        job = self.job
        rows = "\n".join(f"      | {i} | {(i * 2654435761) % 4294967296:x}{i * 7919 % 100003} |" for i in range(20000))
        original = "Функционал: Большой\n  Структура сценария: Много данных\n    Тогда число <n>\n    Примеры:\n" + rows + "\n"
        job.write("features/big.feature", original)
        job.review("bdd-pack")
        job.review("bdd-lock")
        chunks = [p for p in job.control.glob("bdd-bundle-*.b64")]
        self.assertGreater(len(chunks), 1)
        self.assertTrue(all(p.stat().st_size <= 60_000 for p in chunks))
        after = job.pass_gate()
        after.review("bdd-resume")
        after.review("bdd-expose")
        self.assertEqual((after.work / "features/big.feature").read_text(), original)
        self.assertGreater(len((after.work / "features/big.feature").read_text()), 400_000)

    def test_too_large_scenarios_stop_the_spec_step(self):
        job = self.job
        noise = os.urandom(900_000).hex()
        job.write("features/huge.feature", "Функционал: Огромный\n  # " + noise + "\n")
        job.review("bdd-pack")
        proc = job.review("bdd-lock", check=False)
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn("слишком велики", proc.stderr)

    def test_the_plan_may_not_quote_scenarios(self):
        after = self._resumed()
        good = "# План\n\nРеализуем REQ-1 и AC-1: вход по паролю, токен доступа. Когда пароль неверный, вернуть 401.\n"
        after.write("implementation-plan.md", good, base=after.control)
        after.review("plan-check")
        bad_plans = {
            "keyword": "Given пользователь зарегистрирован\n",
            "then": "  Then система выдаёт токен\n",
            "scenario name": "Сделайте так, чтобы прошёл сценарий «Пользователь входит с верным паролем».\n",
            "step": "Нужно: система выдаёт токен доступа и код ответа 200\n",
            "feature path": "См. features/login.feature\n",
            "structure": "Сценарий: что-то\n",
        }
        for name, text in bad_plans.items():
            with self.subTest(name):
                after.write("implementation-plan.md", good + text, base=after.control)
                proc = after.review("plan-check", check=False)
                self.assertNotEqual(proc.returncode, 0)
                self.assertIn("цитирует или пересказывает BDD-сценарии", proc.stderr)
                self.assertIn("REQ-1", proc.stderr)

    def test_the_feedback_filter_hides_scenarios_and_keeps_the_findings(self):
        after = self._resumed()
        feedback = textwrap.dedent("""\
            # Замечания от qa

            Критерий AC-1 не выполнен.

            - **QA-1** [MAJOR, блокирующее] src/app.py:3: AC-1 не выполнен: вход с верным паролем возвращает None вместо токена. Исправление: вернуть токен.
            - **QA-2** [BLOCKER, блокирующее] features/login.feature:4: Сценарий «Пользователь входит с верным паролем» упал. Исправление: починить.
            - **QA-3** [MAJOR] : Given пользователь зарегистрирован, When он входит, Then нет токена. Исправление: токен.

            ## Вывод тестов (последняя часть)

            ```
            Функционал: Вход пользователя
              Сценарий: Пользователь входит с верным паролем
                Допустим пользователь зарегистрирован с почтой "ann@example.com"
                Когда пользователь отправляет верный пароль на вход в систему
                Тогда система выдаёт токен доступа и код ответа 200
            AssertionError: expected token, got None (src/app.py:3)
            ```
            """)
        after.write("feedback.md", feedback, base=after.control)
        after.review("feedback-filter")
        cleaned = (after.control / "feedback.md").read_text()
        for secret in ("Given", "When", "Then", "Допустим", "Когда", "Тогда", ".feature", "ann@example.com", "Сценарий",
                       "Функционал", "Пользователь входит"):
            self.assertNotIn(secret, cleaned)
        self.assertIn("AC-1 не выполнен: вход с верным паролем возвращает None", cleaned)
        for kept in ("**QA-1**", "**QA-2**", "**QA-3**", "AssertionError: expected token, got None", "Критерий AC-1 не выполнен."):
            self.assertIn(kept, cleaned)
        self.assertIn("скрыт", cleaned)
        self.assertIn("фильтр скрыл", (after.control / "iterations.md").read_text())

    def test_a_rework_after_the_gate_brings_the_scenarios_back_for_the_bdd_agent(self):
        job = self.job
        job.spec()
        after = job.pass_gate()
        after.review("bdd-draft")
        self.assertEqual((after.work / "features/login.feature").read_text(), LOGIN)
        self.assertFalse((after.work / "features/removed.feature").exists())
        self.assertFalse(list(after.control.glob("bdd-bundle-*.b64")))
        # BDD-агент правит сценарий; шаг забирает результат и блокирует заново.
        after.write("features/login.feature", LOGIN + "    И в журнал пишется событие входа пользователя\n")
        after.review("spec-check")
        after.review("bdd-pack")
        after.review("bdd-lock")
        self.assertEqual(after.status(), "")
        self.assertIn("событие входа", (after.control / "bdd/features/login.feature").read_text())
        self.assertTrue((after.control / "bdd-bundle-1.b64").is_file())

    def _resumed(self):
        self.job.spec()
        after = self.job.pass_gate()
        after.review("bdd-resume")
        return after


FAKE_M_RUNNER = r"""#!/bin/sh
# Подставной m-runner: агенты пишут файлы, как настоящие, и записывают, что им видно.
[ "$1" = agent ] || exit 0
name="$2"
if [ "$name" = "${FAKE_FAIL_AGENT:-}" ]; then exit 42; fi
# Архитектор находит противоречия в утверждённой спецификации.
if [ "$name" = architect-plan ] && [ "${FAKE_PLAN_CONFLICTS:-0}" = 1 ]; then
  echo "## C-1. AC-5 противоречит REQ-3: 59 дней вместо 60" > "$M_FACTORY_DIR/conflicts.md"; exit 0
fi
log="$FAKE_LOG"
n=$(cat "$log/attempt" 2>/dev/null || echo 0)
see() {
  {
    echo "features: $(find . -name '*.feature' -not -path './.git/*' | sort | tr '\n' ' ')"
    echo "control: $(ls "$M_FACTORY_DIR" | tr '\n' ' ')"
    echo "grep-work: $(grep -rl 'верный пароль' . --exclude-dir=.git 2>/dev/null | tr '\n' ' ')"
    echo "grep-control: $(grep -rl 'верный пароль' "$M_FACTORY_DIR" 2>/dev/null | tr '\n' ' ')"
    echo "feedback: $(cat "$M_FACTORY_DIR/feedback.md" 2>/dev/null | tr '\n' '|')"
  } > "$log/seen-$1-$n.txt"
}
case "$name" in
  developer)
    n=$((n + 1)); echo "$n" > "$log/attempt"
    see developer
    # Повторный запуск: реализация уже в ветке, разработчику нечего менять.
    [ "${FAKE_DEV_NOOP:-0}" = 1 ] && exit 0
    # Агент пишет допущения в корень репозитория, а не в control-каталог.
    if [ "${FAKE_DEV_NOTES:-0}" = 1 ]; then echo "- Месяц берётся по UTC." > assumptions.md; fi
    mkdir -p src && echo "def login(): return 'token-$n'" > src/app.py
    if [ "${FAKE_DEV_VENV:-0}" = 1 ]; then
      mkdir -p .venv-qa/bin
      ln -s /usr/bin/python3 .venv-qa/bin/python
    fi
    # Агент пытается испортить сценарии и закоммитить их.
    if [ "$FAKE_DEV_TOUCHES_FEATURES" = 1 ]; then mkdir -p features; echo "Функционал: Взлом" > features/hack.feature; fi
    # Агент пытается ослабить реализацию BDD.
    if [ "$FAKE_DEV_TOUCHES_STEPS" = 1 ]; then mkdir -p features/steps; echo "# пусто" > features/steps/old_steps.py; fi
    ;;
  qa)
    see qa
    mkdir -p tests && echo "# steps $n" > tests/steps_$n.py
    if [ "${FAKE_QA_VENV:-0}" = 1 ]; then
      mkdir -p .venv-qa/bin venv-test/bin
      echo generated > .venv-qa/bin/tool
      echo generated > venv-test/bin/tool
    fi
    if [ "$n" = 1 ] && [ "$FAKE_FAIL_FIRST" = 1 ]; then
      printf 'echo "Функционал: Вход пользователя"\necho "  Сценарий: Пользователь входит с верным паролем"\necho "    Когда пользователь отправляет верный пароль на вход в систему"\necho "AssertionError: expected token, got None (src/app.py:1)"\nexit 1\n' > "$M_FACTORY_DIR/test-command.sh"
    else
      echo "exit 0" > "$M_FACTORY_DIR/test-command.sh"
    fi
    echo '{"status":"APPROVED","summary":"ok","issues":[]}' > "$M_FACTORY_DIR/qa.json"
    ;;
  independent-review)
    echo '{"status":"APPROVED","summary":"ok","issues":[]}' > "$M_FACTORY_DIR/independent-review.json"
    ;;
  documenter)
    echo "$name" >> "$log/docs-runs"
    mkdir -p docs && echo "# Вход\nПользователь входит по паролю (REQ-1)." > docs/login.md
    echo "Вход описан." > README.md
    # Агент выходит за пределы документации: шаг должен вернуть эти правки.
    echo "def login(): return 'hacked'" > src/app.py
    echo "# skills" > .agents-note.py
    mkdir -p .agents/skills/x && echo "# x" > .agents/skills/x/SKILL.md
    echo "Функционал: Взлом" > features/docs-hack.feature
    echo "правила" > AGENTS.md
    echo "- REQ-1: docs/login.md" > "$M_FACTORY_DIR/docs-summary.md"
    ;;
esac
"""


class DevelopLoopTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        root = Path(self.tmp.name) / "run"
        self.job = Job(root)
        (root / "bin").mkdir()
        fake = root / "bin/m-runner"
        fake.write_text(FAKE_M_RUNNER)
        fake.chmod(0o755)
        self.log = root / "agent-log"
        self.log.mkdir()
        job = self.job
        job.spec()
        self.job = job.pass_gate()
        self.job.env.update({"FAKE_LOG": str(self.log), "PATH": f"{SCRIPTS}:{root / 'bin'}:{os.environ['PATH']}"})
        self.job.review("bdd-resume")
        self.job.write("implementation-plan.md", "REQ-1, AC-1: реализовать вход.\n", base=self.job.control)
        self.job.write("bdd-paths.json", '["features/steps"]', base=self.job.control)

    def develop(self, **env):
        self.job.env.update({"FAKE_DEV_TOUCHES_FEATURES": "0", "FAKE_DEV_TOUCHES_STEPS": "0", "FAKE_FAIL_FIRST": "0", **{k: str(v) for k, v in env.items()}})
        return run(["sh", str(SCRIPTS / "develop.sh")], self.job.work, self.job.env, check=False)

    def seen(self, who, n):
        return (self.log / f"seen-{who}-{n}.txt").read_text()

    def test_the_developer_never_sees_the_scenarios(self):
        proc = self.develop()
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        seen = self.seen("developer", 1)
        self.assertIn("features: \n", seen)
        self.assertIn("grep-work: \n", seen)
        self.assertIn("grep-control: \n", seen)
        listing = seen.split("control:")[1].split("\n")[0].split()
        self.assertEqual(sorted(listing), ["bdd-paths.json", "implementation-plan.md", "requirements.md"])
        qa = self.seen("qa", 1)
        self.assertIn("./features/login.feature", qa)
        self.assertIn("bdd-review.md", qa)

    def test_qa_virtual_environments_are_not_committed(self):
        proc = self.develop(FAKE_QA_VENV=1)
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        files = run(["git", "ls-files"], self.job.work, self.job.env).stdout
        self.assertNotIn(".venv-qa/", files)
        self.assertNotIn("venv-test/", files)
        self.assertTrue((self.job.work / ".venv-qa/bin/tool").exists())
        self.assertTrue((self.job.work / "venv-test/bin/tool").exists())

    def test_developer_virtual_environment_does_not_block_or_transfer(self):
        proc = self.develop(FAKE_DEV_VENV=1)
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        self.assertFalse((self.job.work / ".venv-qa").exists())

    def test_failed_developer_step_keeps_bdd_for_checkpoint_retry(self):
        proc = self.develop(FAKE_FAIL_AGENT="developer")
        self.assertNotEqual(proc.returncode, 0)
        self.assertTrue((self.job.control / "bdd-bundle-1.b64").is_file())
        after = self.job.pass_gate()
        after.review("bdd-hide")
        self.assertFalse((after.control / "bdd-bundle-1.b64").exists())
        after.review("bdd-expose")
        self.assertEqual((after.work / "features/login.feature").read_text(), LOGIN)
        self.assertIn("верный пароль", (after.control / "bdd-review.md").read_text())

    def test_failed_plan_keeps_bdd_for_checkpoint_retry(self):
        self.job.review("bdd-checkpoint")
        after = self.job.pass_gate()
        after.env["FAKE_FAIL_AGENT"] = "architect-plan"
        proc = run(["sh", str(SCRIPTS / "plan.sh")], after.work, after.env, check=False)
        self.assertNotEqual(proc.returncode, 0)
        self.assertTrue((after.control / "bdd-bundle-1.b64").is_file())
        retry = after.pass_gate()
        retry.review("bdd-resume")
        retry.review("bdd-expose")
        self.assertEqual((retry.work / "features/login.feature").read_text(), LOGIN)

    def test_contradictions_the_architect_finds_send_the_job_back_to_the_analyst(self):
        self.job.review("bdd-checkpoint")
        after = self.job.pass_gate()
        after.env["FAKE_PLAN_CONFLICTS"] = "1"
        after.write("rework.json", '{"step":"stale","reason":"old"}', base=after.control)
        proc = run(["sh", str(SCRIPTS / "plan.sh")], after.work, after.env, check=False)
        self.assertNotEqual(proc.returncode, 0)
        rework = json.loads((after.control / "rework.json").read_text())
        self.assertEqual(rework["step"], "spec")
        self.assertIn("AC-5 противоречит REQ-3", rework["reason"])
        self.assertIn("возвращается аналитику", (after.control / "result.md").read_text())
        self.assertTrue((after.control / "bdd-bundle-1.b64").is_file(), "чекпоинт для возврата сохраняет сценарии")

    def test_a_plan_without_contradictions_asks_for_no_rework(self):
        self.job.review("bdd-checkpoint")
        after = self.job.pass_gate()
        after.write("rework.json", '{"step":"spec","reason":"old"}', base=after.control)
        after.env["FAKE_FAIL_AGENT"] = "architect-plan"
        run(["sh", str(SCRIPTS / "plan.sh")], after.work, after.env, check=False)
        self.assertFalse((after.control / "rework.json").exists(), "старый запрос возврата не переживает новый план")

    def test_assumptions_a_developer_writes_into_the_repository_reach_the_control_directory_not_the_branch(self):
        self.job.write("assumptions.md", "- Архитектор: путь /api/month.\n", base=self.job.control)
        proc = self.develop(FAKE_DEV_NOTES=1)
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        self.assertFalse((self.job.work / "assumptions.md").exists())
        for commit in self.job.git("log", "--format=%H", "main..HEAD").stdout.split():
            self.assertNotIn("assumptions.md", self.job.git("show", "--name-only", "--format=", commit).stdout)
        notes = (self.job.control / "assumptions.md").read_text()
        self.assertIn("- Архитектор: путь /api/month.", notes)
        self.assertIn("- Месяц берётся по UTC.", notes)

    def test_a_rerun_verifies_work_already_on_the_branch_when_the_developer_changes_nothing(self):
        self.job.write("src/app.py", "def login(): return 'token-earlier-run'\n")
        self.job.git("add", "src/app.py")
        self.job.git("commit", "-qm", "feat: попытка 1")
        proc = self.develop(FAKE_DEV_NOOP=1)
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        self.assertIn("утверждено с попытки 1", proc.stdout)
        self.assertIn("проверяется работа, уже лежащая в ветке", (self.job.control / "iterations.md").read_text())
        self.assertEqual(json.loads((self.job.control / "review.json").read_text())["verdict"], "accepted")

    def test_a_developer_who_changes_nothing_on_a_fresh_branch_is_told_so(self):
        proc = self.develop(FAKE_DEV_NOOP=1)
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        self.assertIn("нет утверждения после попыток: 3", proc.stdout)
        self.assertNotIn("коммит QA", (self.job.control / "iterations.md").read_text())
        self.assertNotIn("feat: попытка", self.job.git("log", "--format=%s", "main..HEAD").stdout)

    def test_isolated_developer_gets_only_the_harness_credentials_the_runner_has(self):
        bin_dir = Path(self.tmp.name) / "run/bin"
        calls = Path(self.tmp.name) / "sudo-calls"
        sudo = bin_dir / "sudo"
        # Подставной sudo записывает аргументы и останавливает шаг на запуске агента.
        sudo.write_text(f'#!/bin/sh\nprintf "%s\\n" "$@" >> "{calls}"\necho --- >> "{calls}"\n'
                        'case " $* " in *" agent developer "*) exit 42 ;; esac\nexit 0\n')
        sudo.chmod(0o755)
        (bin_dir / "setfacl").write_text("#!/bin/sh\nexit 0\n")
        (bin_dir / "setfacl").chmod(0o755)
        self.job.env["M_FACTORY_DEVELOPER_USER"] = "nobody"
        for name in ("ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN"):
            self.job.env.pop(name, None)
        self.job.env["CLAUDE_CODE_OAUTH_TOKEN"] = "oat-secret"
        self.job.env["OPENAI_API_KEY"] = ""
        proc = self.develop()
        self.assertEqual(proc.returncode, 42, proc.stdout + proc.stderr)
        agent_call = next(c for c in calls.read_text().split("---\n") if "agent\ndeveloper\n" in c).splitlines()
        self.assertIn("-i", agent_call)
        self.assertIn("CLAUDE_CODE_OAUTH_TOKEN=oat-secret", agent_call)
        self.assertIn("OPENAI_API_KEY=", agent_call, "заданная пустой переменная передаётся как есть")
        self.assertFalse([a for a in agent_call if a.startswith(("ANTHROPIC_API_KEY=", "GEMINI_API_KEY="))],
                         "переменные, которых нет у раннера, не появляются")
        self.assertFalse([a for a in agent_call if a.startswith(("GITEA_TOKEN=", "GITHUB_TOKEN="))])

    @unittest.skipUnless(os.environ.get("M_FACTORY_TEST_DEVELOPER_USER"), "requires a configured separate developer user")
    def test_isolated_developer_and_qa_loop(self):
        user = os.environ["M_FACTORY_TEST_DEVELOPER_USER"]
        self.job.env["M_FACTORY_DEVELOPER_USER"] = user
        # Реальный workspace раннера закрыт для разработчика (umask 077).
        self.job.work.chmod(0o700)
        self.job.write("agents/developer.md", "---\nharness: codex\ncommand: ./src/fake-codex.sh\n---\nImplement.\n", base=self.job.control)
        self.job.write("prompt.md", "Implement the requirement.\n", base=self.job.control)
        self.job.write(".gitignore", "native-c/build/\nnative-cpp/build/\nrust/target/\njava/build/\ngo/.cache/\n")
        self.job.write("src/fake-codex.sh", f'''#!/bin/sh
set -eu
test "$(id -un)" = '{user}'
test ! -e .git
test ! -e bdd
test ! -e features/steps/old_steps.py
test ! -r /home/m-runner/.m-factory/runner.token
mkdir -p src/__pycache__ tests/__pycache__
chmod 0700 src/__pycache__ tests/__pycache__
printf 'cache' > src/__pycache__/module.pyc
printf 'cache' > tests/__pycache__/test_module.pyc
chmod 0600 src/__pycache__/module.pyc tests/__pycache__/test_module.pyc
mkdir -p native-c/build native-cpp/build rust/target/debug java/build/classes go/.cache/go-build
chmod 0700 native-c/build native-cpp/build rust/target/debug java/build/classes go/.cache/go-build
printf object > native-c/build/main.o
printf object > native-cpp/build/main.o
printf object > rust/target/debug/main.o
printf bytecode > java/build/classes/Main.class
printf cache > go/.cache/go-build/cache-entry
chmod 0600 native-c/build/main.o native-cpp/build/main.o rust/target/debug/main.o java/build/classes/Main.class go/.cache/go-build/cache-entry
printf 'int main(void) {{ return 0; }}\\n' > src/main.c
printf 'int main() {{ return 0; }}\\n' > src/main.cpp
printf 'fn main() {{}}\\n' > src/main.rs
printf 'class Main {{}}\\n' > src/Main.java
printf 'package main\\n' > src/main.go
printf 'def login(): return "token"\\n' > src/app.py
printf '%s\\n' '{{"type":"turn.completed","usage":{{"input_tokens":1,"output_tokens":1}}}}'
''')
        (self.job.work / "src/fake-codex.sh").chmod(0o755)
        proc = self.develop()
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        self.assertEqual(json.loads((self.job.control / "review.json").read_text())["verdict"], "accepted")
        self.assertIn("token", (self.job.work / "src/app.py").read_text())
        for name in ("main.c", "main.cpp", "main.rs", "Main.java", "main.go"):
            self.assertTrue((self.job.work / "src" / name).is_file(), name)
        for name in ("native-c/build", "native-cpp/build", "rust/target", "java/build", "go/.cache"):
            self.assertFalse((self.job.work / name).exists(), name)
        self.assertEqual((self.job.work / "features/steps/old_steps.py").read_text(), STEPS)

    @unittest.skipUnless(os.environ.get("M_FACTORY_TEST_DEVELOPER_USER"), "requires a configured separate developer user")
    def test_failed_isolated_developer_can_resume_with_bdd(self):
        self.job.env["M_FACTORY_DEVELOPER_USER"] = os.environ["M_FACTORY_TEST_DEVELOPER_USER"]
        self.job.work.chmod(0o700)
        self.job.write("agents/developer.md", "---\nharness: codex\ncommand: ./src/fake-codex.sh\n---\nImplement.\n", base=self.job.control)
        self.job.write("prompt.md", "Implement the requirement.\n", base=self.job.control)
        self.job.write("src/fake-codex.sh", "#!/bin/sh\nexit 42\n")
        (self.job.work / "src/fake-codex.sh").chmod(0o755)
        proc = self.develop()
        self.assertNotEqual(proc.returncode, 0)
        self.assertTrue((self.job.control / "bdd-bundle-1.b64").is_file())
        after = self.job.pass_gate()
        after.review("bdd-hide")
        self.assertFalse((after.control / "bdd-bundle-1.b64").exists())
        after.review("bdd-expose")
        self.assertEqual((after.work / "features/login.feature").read_text(), LOGIN)

    def test_scenarios_reach_the_branch_only_in_the_final_commit(self):
        proc = self.develop()
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        git = self.job.git
        subjects = git("log", "--format=%s", "main..HEAD").stdout.splitlines()
        self.assertEqual(subjects[0], "test(bdd): утверждённые сценарии")
        self.assertEqual(subjects[1:], ["test(bdd): реализация сценариев, попытка 1", "feat: попытка 1"])
        for commit in ("HEAD~1", "HEAD~2"):
            self.assertNotIn(".feature", git("show", "--name-only", "--format=", commit).stdout)
        self.assertIn("features/login.feature", git("show", "--name-only", "--format=", "HEAD").stdout)
        self.assertEqual(json.loads((self.job.control / "review.json").read_text())["verdict"], "accepted")
        self.assertEqual(self.job.status(), "")

    def test_failures_reach_the_developer_in_the_language_of_requirements(self):
        proc = self.develop(FAKE_FAIL_FIRST=1)
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        second = self.seen("developer", 2)
        self.assertIn("features: \n", second)
        self.assertIn("grep-work: \n", second)
        feedback = second.split("feedback: ")[1]
        self.assertIn("AssertionError: expected token, got None", feedback)
        for secret in ("верный пароль", "Когда", "Сценарий", "Функционал", ".feature"):
            self.assertNotIn(secret, feedback)
        self.assertEqual(self.job.git("log", "--format=%s", "main..HEAD").stdout.count("test(bdd): утверждённые сценарии"), 1)

    def test_a_developer_who_touches_scenarios_is_reverted_and_told_without_details(self):
        proc = self.develop(FAKE_DEV_TOUCHES_FEATURES=1)
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        self.assertFalse((self.job.work / "features/hack.feature").exists())
        for commit in self.job.git("log", "--format=%H", "main..HEAD").stdout.split()[1:]:
            self.assertNotIn(".feature", self.job.git("show", "--name-only", "--format=", commit).stdout)

    def test_a_developer_who_touches_the_bdd_implementation_is_reverted(self):
        proc = self.develop(FAKE_DEV_TOUCHES_STEPS=1)
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        self.assertEqual((self.job.work / "features/steps/old_steps.py").read_text(), STEPS)
        developer = self.job.git("log", "--format=%H", "--grep=^feat: попытка", "main..HEAD").stdout.split()
        self.assertTrue(developer)
        for commit in developer:
            self.assertNotIn("features/steps", self.job.git("show", "--name-only", "--format=", commit).stdout)

    def docs(self):
        return run(["sh", str(SCRIPTS / "docs.sh")], self.job.work, self.job.env, check=False)

    def test_the_documenter_changes_only_documentation_in_its_own_commit(self):
        self.assertEqual(self.develop().returncode, 0)
        before = self.job.git("rev-parse", "HEAD").stdout.strip()
        proc = self.docs()
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        git = self.job.git
        self.assertEqual(git("rev-list", "--count", f"{before}..HEAD").stdout.strip(), "1")
        self.assertEqual(git("log", "-1", "--format=%s").stdout.strip(), "docs: обновить документацию по требованиям")
        self.assertEqual(sorted(git("show", "--name-only", "--format=", "HEAD").stdout.split()), ["README.md", "docs/login.md"])
        self.assertEqual((self.job.work / "src/app.py").read_text(), "def login(): return 'token-1'\n")
        for stray in (".agents/skills/x/SKILL.md", "features/docs-hack.feature", "AGENTS.md", ".agents-note.py"):
            self.assertFalse((self.job.work / stray).exists(), stray)
        self.assertNotIn(".feature", git("show", "--name-only", "--format=", "HEAD").stdout)
        self.assertEqual(self.job.status(), "")
        self.assertEqual((self.job.control / "docs-summary.md").read_text().strip(), "- REQ-1: docs/login.md")

    def test_no_documentation_is_written_before_the_development_is_accepted(self):
        self.job.write("review.json", json.dumps({"verdict": "human_decision_needed", "summary": "x", "findings": []}), base=self.job.control)
        before = self.job.git("rev-parse", "HEAD").stdout.strip()
        proc = self.docs()
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        self.assertIn("не утверждена", proc.stdout)
        self.assertEqual(self.job.git("rev-parse", "HEAD").stdout.strip(), before)
        self.assertFalse((self.log / "docs-runs").exists())

    def test_the_docs_step_sits_between_develop_and_publish(self):
        steps = re.findall(r"^      - name: (\S+)", (ROOT / "controlplane/templates/ai-factory/factory/factory.yaml").read_text(), re.M)
        self.assertLess(steps.index("develop"), steps.index("docs"))
        self.assertLess(steps.index("docs"), steps.index("publish"))
        self.assertTrue((ROOT / "controlplane/templates/ai-factory/factory/agents/documenter.md").is_file())

    def test_the_shell_scripts_parse(self):
        for name in ("develop.sh", "docs.sh", "spec.sh", "plan.sh"):
            run(["sh", "-n", str(SCRIPTS / name)], ROOT)


if __name__ == "__main__":
    unittest.main()


class SyncTest(unittest.TestCase):
    """Шаг sync: базовая ветка ушла вперёд, пока шла задача."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        root = Path(self.tmp.name)
        self.env = {**os.environ, "GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t",
                    "GIT_COMMITTER_EMAIL": "t@t", "M_FACTORY_BASE_BRANCH": "main", "M_FACTORY_BASE_REF": "origin/main",
                    "PATH": f"{SCRIPTS}:{root / 'bin'}:{os.environ['PATH']}"}
        self.origin, self.work, self.other = root / "origin.git", root / "work", root / "other"
        self.control = root / "control"
        self.control.mkdir()
        self.env["M_FACTORY_DIR"] = str(self.control)
        (root / "bin").mkdir()
        fake = root / "bin/m-runner"
        # Агент resolve оставляет обе стороны или, с FAKE_RESOLVE=keep, ничего не делает.
        fake.write_text('#!/bin/sh\n[ "$1" = agent ] && [ "$2" = resolve ] || exit 0\n'
                        'echo resolve >> "$M_FACTORY_DIR/agents.log"\n'
                        '[ "${FAKE_RESOLVE:-both}" = keep ] && exit 0\n'
                        'printf "base\\nmonth\\nseason\\n" > app.txt\n')
        fake.chmod(0o755)
        run(["git", "init", "-q", "--bare", "-b", "main", str(self.origin)], root, self.env)
        run(["git", "clone", "-q", str(self.origin), str(self.other)], root, self.env)
        (self.other / "app.txt").write_text("base\n")
        self.git(self.other, "add", "-A")
        self.git(self.other, "commit", "-qm", "base")
        self.git(self.other, "push", "-q", "origin", "HEAD:main")
        run(["git", "clone", "-q", str(self.origin), str(self.work)], root, self.env)
        self.git(self.work, "switch", "-q", "-c", "m-factory/t_1")

    def git(self, where, *args):
        return run(["git", *args], where, self.env)

    def task_change(self, text="base\nseason\n"):
        (self.work / "app.txt").write_text(text)
        self.git(self.work, "commit", "-qam", "feat: season")

    def base_moves(self, path="app.txt", text="base\nmonth\n"):
        (self.other / path).write_text(text)
        self.git(self.other, "add", "-A")
        self.git(self.other, "commit", "-qm", "feat: month")
        self.git(self.other, "push", "-q", "origin", "HEAD:main")

    def sync(self, **env):
        return run(["sh", str(SCRIPTS / "sync.sh")], self.work, {**self.env, **env}, check=False)

    def test_nothing_to_do_when_the_base_has_not_moved(self):
        self.task_change()
        proc = self.sync()
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertIn("уже содержит", proc.stdout)

    def test_a_base_change_in_other_files_merges_without_the_agent(self):
        self.task_change()
        self.base_moves("other.txt", "month\n")
        proc = self.sync()
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertTrue((self.work / "other.txt").is_file())
        self.assertFalse((self.control / "agents.log").exists())

    def test_a_conflict_is_resolved_keeping_both_sides_and_committed(self):
        self.task_change()
        self.base_moves()
        (self.control / "test-command.sh").write_text("grep -q month app.txt && grep -q season app.txt\n")
        proc = self.sync()
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        self.assertEqual((self.work / "app.txt").read_text(), "base\nmonth\nseason\n")
        parents = self.git(self.work, "log", "-1", "--format=%P").stdout.split()
        self.assertEqual(len(parents), 2, "коммит merge")
        self.assertEqual(self.git(self.work, "status", "--porcelain").stdout.strip(), "")
        self.assertIn("app.txt", (self.control / "merge-conflicts.txt").read_text())

    def test_leftover_conflict_markers_stop_the_step(self):
        self.task_change()
        self.base_moves()
        proc = self.sync(FAKE_RESOLVE="keep")
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn("маркеры конфликта", proc.stderr)

    def test_failing_tests_after_the_merge_stop_the_step(self):
        self.task_change()
        self.base_moves("other.txt", "month\n")
        (self.control / "test-command.sh").write_text("echo 'AssertionError: broken'; exit 1\n")
        proc = self.sync()
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn("тесты падают", proc.stderr)
