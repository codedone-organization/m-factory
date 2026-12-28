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
        kept = ["bdd-checksum", "requirements.md", "acceptance-criteria.md", "bdd-summary.md", "bdd-review.md",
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
        self.assertEqual(after.status(), "")
        self.assertEqual(after.features(), ["features/existing.feature", "features/removed.feature"])
        self.assertEqual((after.work / "features/existing.feature").read_text(), EXISTING)
        self.assertNotIn("bdd-review.md", after.control_files())
        self.assertNotIn("bdd-summary.md", after.control_files())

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
    mkdir -p src && echo "def login(): return 'token-$n'" > src/app.py
    # Агент пытается испортить сценарии и закоммитить их.
    if [ "$FAKE_DEV_TOUCHES_FEATURES" = 1 ]; then mkdir -p features; echo "Функционал: Взлом" > features/hack.feature; fi
    # Агент пытается ослабить реализацию BDD.
    if [ "$FAKE_DEV_TOUCHES_STEPS" = 1 ]; then echo "# пусто" > features/steps/old_steps.py; fi
    ;;
  qa)
    see qa
    mkdir -p tests && echo "# steps $n" > tests/steps_$n.py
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
        self.assertIn("features: ./features/existing.feature ./features/removed.feature", seen)
        self.assertIn("grep-work: \n", seen)
        self.assertIn("grep-control: \n", seen)
        listing = seen.split("control:")[1].split("\n")[0].split()
        self.assertEqual(sorted(listing), ["bdd-checksum", "bdd-commit", "bdd-paths.json", "implementation-plan.md", "requirements.md"])
        qa = self.seen("qa", 1)
        self.assertIn("./features/login.feature", qa)
        self.assertIn("bdd-review.md", qa)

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
        self.assertIn("features: ./features/existing.feature ./features/removed.feature", second)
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
