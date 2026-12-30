#!/usr/bin/env python3
"""Детерминированные помощники пайплайна ai-factory: хранение и блокировка BDD-сценариев, защита
тестов и вердикты ревьюеров. Ответ модели здесь может сделать результат только строже: падающие
тесты, блокирующие замечания, отсутствующий или нечитаемый вердикт означают CHANGES_REQUIRED.

Сценарии (*.feature) разработчик и архитектор не видят. После шага spec они лежат в $M_FACTORY_DIR/bdd/,
через gate проходят файлами bdd-bundle-N.b64, а после gate живут в хранилище bdd-vault рядом с
control-каталогом (вне рабочей копии и вне $M_FACTORY_DIR). В рабочую копию их выкладывает только
фаза QA (bdd-expose) и убирает перед следующей попыткой разработчика (bdd-hide).

Реализацию BDD (определения шагов и обвязку) пишет только QA. Разработчик её не меняет: шаг возвращает
файлы в каталогах из bdd-paths.json архитектора и любые файлы с определениями шагов, где бы они ни лежали.

Использование (внутри шага, с заданным $M_FACTORY_DIR):
  factory_review.py bdd-draft           spec: вернуть прежние сценарии в рабочую копию для доработки
  factory_review.py bdd-pack            spec: забрать *.feature из рабочей копии в $M_FACTORY_DIR/bdd/
  factory_review.py bdd-lock            записать контрольную сумму сценариев и файлы для gate
  factory_review.py bdd-resume          после gate: сверить сценарии с контрольной суммой, спрятать их в хранилище
  factory_review.py bdd-hide            убрать сценарии из рабочей копии и из control-каталога
  factory_review.py bdd-expose          выложить сценарии в рабочую копию и control-каталог (фаза QA)
  factory_review.py bdd-restore ROLE    вернуть изменённые *.feature (ROLE: developer | qa), а для developer и
                                        реализацию BDD; отметить в guard.json
  factory_review.py bdd-check           упасть, если сценарии отличаются от утверждённых
  factory_review.py bdd-publish         закоммитить утверждённые сценарии (после приёмки или по итогам попыток)
  factory_review.py review-md           записать bdd-review.md для gate
  factory_review.py plan-check          упасть, если implementation-plan.md цитирует сценарии
  factory_review.py bdd-paths           проверить bdd-paths.json архитектора: где лежит реализация BDD
  factory_review.py feedback-filter     вычистить из feedback.md тексты сценариев и пути к *.feature
  factory_review.py scope ROLE          защитить скиллы архитектора; для documenter вернуть всё, кроме документации
  factory_review.py clean               удалить новые кэши и артефакты сборки (__pycache__ и т. п.)
  factory_review.py notes               перенести assumptions.md из корня репозитория в control-каталог
  factory_review.py guard               добавить в guard.json замечания об ослаблении тестов
  factory_review.py plan-skills         проверить скиллы, дополнить план и закоммитить новые скиллы
  factory_review.py judge NAME TESTS    оценить NAME.json (qa, independent-review)
  factory_review.py accept              записать review.json со статусом accepted и result.md
  factory_review.py exhausted MAX       записать review.json со статусом human_decision_needed и result.md
"""

from __future__ import annotations

import base64
import hashlib
import json
import os
import posixpath
import pwd
import re
import shutil
import subprocess
import sys
import tempfile
import zlib
from pathlib import Path

D = Path(os.environ.get("M_FACTORY_DIR", "."))
BASE = os.environ.get("M_FACTORY_BASE_REF", "origin/HEAD")
BLOCKING = {"BLOCKER", "CRITICAL"}
# Сценарии проходят через gate файлами bdd-bundle-N.b64: один контрольный файл не больше 64 КиБ.
BUNDLE_CHUNK = 60_000
BUNDLE_CHUNKS = 8
VAULT = "bdd-vault"
GENERIC_FIX = "Реализуйте поведение по требованиям и критериям приёмки, не изменяя защищённые файлы."
TEST_FILE = re.compile(r"(^|/)(tests?/|test_[^/]*\.py$|[^/]*_test\.(py|go)$|[^/]*Tests?\.java$|[^/]*IT\.java$|"
                       r"[^/]*\.(test|spec)\.[^/]+$|conftest\.py$)")
TEST_CASES = re.compile(r"\bdef test_|@Test\b|\bit\(|\btest\(|func Test[A-Z]")
ASSERTS = re.compile(r"\bassert|\bexpect\(|\bassertThat\(|\bverify\(|\bt\.(?:Error|Fatal)")
SKIPS = re.compile(r"pytest\.mark\.skip|pytest\.skip\(|pytest\.mark\.xfail|@Disabled\b|@Ignore\b|\bxit\(|\.skip\(|"
                   r"\bt\.Skip\(|unittest\.skip|collect_ignore")
# Реализация BDD: каталоги и файлы из bdd-paths.json (их выбирает архитектор), каталоги шагов Cucumber
# (features/step_definitions, features/steps, features/support) и любой исходник, который импортирует
# BDD-фреймворк: behave, pytest-bdd, Cucumber (JVM, JS), playwright-bdd, jest-cucumber, godog,
# SpecFlow/Reqnroll, cucumber-rs. Признак — импорт, а не слова Given/When/Then: их используют и
# обычные тестовые фреймворки (Ginkgo, Kotest, ScalaTest, hypothesis).
BDD_PATHS = "bdd-paths.json"
STEP_DEF = re.compile(
    r"^\s*(?:from|import)\s+(?:behave|pytest_bdd)\b|"
    r"^\s*import\s+(?:static\s+)?io\.cucumber\.|"
    r"(?:require\(\s*|\bfrom\s+|^\s*import\s+)['\"](?:@cucumber/cucumber|playwright-bdd|jest-cucumber)(?:/[^'\"]*)?['\"]|"
    r"\"github\.com/cucumber/godog(?:/[^\"]*)?\"|"
    r"^\s*using\s+(?:TechTalk\.SpecFlow|Reqnroll)\b|"
    r"^\s*use\s+cucumber::",
    re.M)
STEP_SOURCE = re.compile(r"\.(py|java|kt|kts|groovy|scala|js|jsx|mjs|cjs|ts|tsx|mts|cts|go|cs|rb|rs)$")
STEP_DIRS = re.compile(r"(^|/)features/(step_definitions|steps|support)/")
# Манифесты и lock-файлы зависимостей называют BDD-библиотеки, но подключает их разработчик.
MANIFEST = re.compile(r"(^|/)(pom\.xml|build\.gradle[^/]*|settings\.gradle[^/]*|package\.json|package-lock\.json|"
                      r"yarn\.lock|pnpm-lock\.yaml|go\.mod|go\.sum|pyproject\.toml|setup\.cfg|setup\.py|"
                      r"requirements[^/]*\.txt|Pipfile(\.lock)?|poetry\.lock|uv\.lock|Gemfile(\.lock)?|"
                      r"[^/]*\.csproj|packages\.config|Directory\.Packages\.props|go\.work(\.sum)?|"
                      r"Cargo\.toml|Cargo\.lock|CMakeLists\.txt|conanfile\.(txt|py)|vcpkg\.json|meson\.build)$")
# Каталоги, общие для production-кода и модульных тестов: реализацию BDD в них целиком не объявить.
SHARED_ROOTS = {"src", "lib", "app", "pkg", "internal", "cmd", "test", "tests", "spec", "specs",
                "src/test", "src/main", "src/test/java", "src/test/kotlin", "src/main/java"}
STEP_DEF_MAX_BYTES = 1 << 20
# Скиллы готовит архитектор. Остальные пути определяются планом проекта.
SKILLS = ".agents/skills/"
SKILL_PATH = re.compile(r"\.agents/skills/([a-z0-9][a-z0-9-]*)/SKILL\.md")
CONFIG = re.compile(r"(^|/)(pytest\.ini|tox\.ini|setup\.cfg|pyproject\.toml|conftest\.py|pom\.xml|build\.gradle[^/]*|"
                    r"jest\.config\.[^/]+|vitest\.config\.[^/]+|package\.json)$")
SELECTION = re.compile(r"addopts|testpaths|collect_ignore|norecursedirs|--ignore|--deselect|testPathIgnorePatterns|"
                       r"skipTests|maven\.test\.skip|<excludes?>")


def git(*args: str, check: bool = True) -> str:
    proc = subprocess.run(["git", *args], capture_output=True, text=True, errors="replace")
    if check and proc.returncode != 0:
        sys.exit(f"git {' '.join(args)} failed: {proc.stderr.strip()}")
    return proc.stdout


def show(ref: str, path: str) -> str | None:
    proc = subprocess.run(["git", "show", f"{ref}:{path}"], capture_output=True, text=True, errors="replace")
    return proc.stdout if proc.returncode == 0 else None


def read(name: str) -> str:
    p = D / name
    return p.read_text(encoding="utf-8", errors="replace") if p.is_file() else ""


def guard() -> list[dict]:
    return json.loads(read("guard.json") or "[]")


def add_guard(items: list[dict]) -> None:
    (D / "guard.json").write_text(json.dumps(guard() + items, indent=2))


def issue(n: int, file: str, description: str, fix: str) -> dict:
    return {"id": f"GUARD-{n}", "severity": "BLOCKER", "blocking": True, "file": file, "line": None,
            "description": description, "rationale": "Существующие тесты и утверждённые материалы приёмки нельзя ослаблять.",
            "fix": fix}


# ---------------------------------------------------------------------------
# Хранение сценариев. Бандл: {"files": {путь: текст}, "deleted": [путь, ...]}, то есть *.feature,
# которые задача добавила или изменила, и те, что она удалила.
# ---------------------------------------------------------------------------


def inside(path: str) -> bool:
    """Путь внутри рабочей копии: без абсолютных путей, «..» и служебного каталога .git."""
    parts = Path(path).parts
    return bool(parts) and not Path(path).is_absolute() and not any(part in ("", ".", "..", ".git") for part in parts)


def safe_rel(path: str) -> str:
    """Путь *.feature внутри рабочей копии."""
    if not path.endswith(".feature") or not inside(path):
        sys.exit(f"bdd: недопустимый путь сценария {path!r}")
    return path


def bundle_checksum(bundle: dict) -> str:
    h = hashlib.sha256()
    for path in sorted(bundle["files"]):
        h.update(b"F\0" + path.encode() + b"\0" + bundle["files"][path].encode() + b"\0")
    for path in sorted(bundle["deleted"]):
        h.update(b"D\0" + path.encode() + b"\0")
    return h.hexdigest()


def check_bundle(bundle: object) -> dict:
    if (not isinstance(bundle, dict) or not isinstance(bundle.get("files"), dict)
            or not isinstance(bundle.get("deleted"), list)
            or not all(isinstance(k, str) and isinstance(v, str) for k, v in bundle["files"].items())
            or not all(isinstance(p, str) for p in bundle["deleted"])):
        sys.exit("bdd: сценарии повреждены (ожидаются files и deleted)")
    for path in [*bundle["files"], *bundle["deleted"]]:
        safe_rel(path)
    return bundle


def chunk_name(index: int) -> str:
    return f"bdd-bundle-{index}.b64"


def chunk_names() -> list[str]:
    return [chunk_name(i) for i in range(1, BUNDLE_CHUNKS + 1)]


def write_chunks(bundle: dict) -> None:
    raw = zlib.compress(json.dumps(bundle, ensure_ascii=False, sort_keys=True).encode(), 9)
    text = base64.b64encode(raw).decode()
    chunks = [text[i:i + BUNDLE_CHUNK] for i in range(0, len(text), BUNDLE_CHUNK)] or [""]
    if len(chunks) > BUNDLE_CHUNKS:
        sys.exit(f"bdd: сценарии слишком велики для gate ({len(text)} байт в сжатом виде, лимит {BUNDLE_CHUNKS * BUNDLE_CHUNK}); "
                 "разделите задачу")
    drop_chunks()
    for number, chunk in enumerate(chunks, 1):
        (D / chunk_name(number)).write_text(chunk, encoding="ascii")


def drop_chunks() -> None:
    for name in chunk_names():
        (D / name).unlink(missing_ok=True)


def read_chunks() -> dict | None:
    """Бандл из файлов bdd-bundle-N.b64 в control-каталоге; None, если их нет."""
    parts = []
    for name in chunk_names():
        path = D / name
        if not path.is_file():
            break
        parts.append(path.read_text(encoding="ascii", errors="replace"))
    if not parts:
        return None
    try:
        return check_bundle(json.loads(zlib.decompress(base64.b64decode("".join(parts), validate=True))))
    except (ValueError, zlib.error) as exc:
        sys.exit(f"bdd: не удалось прочитать сценарии из {chunk_name(1)}… ({exc})")


def read_tree() -> dict:
    """Бандл из каталога $M_FACTORY_DIR/bdd/: файлы *.feature и список удалённых в .deleted."""
    root = D / "bdd"
    files = {}
    for path in sorted(p for p in root.rglob("*.feature") if p.is_file() and not p.is_symlink()):
        files[safe_rel(path.relative_to(root).as_posix())] = path.read_text(encoding="utf-8", errors="replace")
    deleted = sorted(line.strip() for line in (root / ".deleted").read_text(encoding="utf-8").splitlines()
                     if line.strip()) if (root / ".deleted").is_file() else []
    return check_bundle({"files": files, "deleted": deleted})


def vault() -> Path:
    return D.resolve().parent / VAULT


def vault_bundle() -> dict | None:
    path = vault() / "bundle.json"
    if not path.is_file():
        return None
    try:
        return check_bundle(json.loads(path.read_text(encoding="utf-8")))
    except ValueError as exc:
        sys.exit(f"bdd: хранилище сценариев повреждено ({exc})")


def approved_sum() -> str:
    want = read("bdd-checksum").strip()
    if not re.fullmatch(r"[0-9a-f]{64}", want):
        sys.exit("bdd: нет контрольной суммы утверждённых сценариев (bdd-checksum); сначала должен выполниться шаг spec")
    return want


def verify(bundle: dict, where: str) -> dict:
    want, got = approved_sum(), bundle_checksum(bundle)
    if got != want:
        sys.exit(f"bdd: сценарии из {where} отличаются от утверждённых (sha256 {got[:16]} != {want[:16]})")
    return bundle


def stash(bundle: dict) -> None:
    """Прячет сценарии в хранилище вне рабочей копии и вне control-каталога."""
    root = vault()
    root.mkdir(mode=0o700, parents=True, exist_ok=True)
    (root / "bundle.json").write_text(json.dumps(bundle, ensure_ascii=False, sort_keys=True), encoding="utf-8")
    for name in ("bdd-review.md", "bdd-summary.md"):
        if (D / name).is_file():
            shutil.move(str(D / name), str(root / name))
    drop_control_copies()


def drop_control_copies() -> None:
    """Убирает сценарии из control-каталога: бандл для gate, каталог bdd/, bdd-review.md и bdd-summary.md."""
    drop_chunks()
    shutil.rmtree(D / "bdd", ignore_errors=True)
    for name in ("bdd-review.md", "bdd-summary.md"):
        (D / name).unlink(missing_ok=True)


def sealed() -> dict:
    """Утверждённые сценарии из хранилища; хранилище создаётся из файлов gate, если его ещё нет."""
    bundle = vault_bundle()
    if bundle is None:
        bundle = read_chunks()
        if bundle is None:
            sys.exit("bdd: нет утверждённых сценариев (bdd-bundle-N.b64); сначала должен выполниться шаг spec и gate approve-bdd. "
                     "Задача, вставшая на gate в старой версии фабрики, вернётся на spec кнопкой «Вернуть на доработку».")
        verify(bundle, "gate")
        stash(bundle)
    return verify(bundle, "хранилища")


def restore_base(path: str) -> None:
    """Возвращает файл к состоянию в HEAD: тот, которого там нет, удаляется."""
    if not inside(path):
        sys.exit(f"bdd: недопустимый путь {path!r}")
    if show("HEAD", path) is None:
        git("reset", "--quiet", "HEAD", "--", path, check=False)
        Path(path).unlink(missing_ok=True)
    else:
        git("checkout", "HEAD", "--", path)


def write_feature(path: str, body: str) -> None:
    target = Path(safe_rel(path))
    if any(p.is_symlink() for p in (target, *target.parents) if str(p) not in ("", ".")):
        sys.exit(f"bdd: путь сценария {path!r} проходит через символическую ссылку")
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_text(body, encoding="utf-8")


def feature_changes() -> list[str]:
    return [p for p in changed_paths() if p.endswith(".feature")]


def spec_nonfeature_state() -> dict:
    """Состояние незакоммиченных файлов вне BDD на начало или конец spec."""
    changed = set(changed_paths())
    status = git("status", "--porcelain", "-z", "--untracked-files=all", "--no-renames").split("\0")
    state = {}
    for line in status:
        path = line[3:]
        if not line or path not in changed or path.endswith(".feature"):
            continue
        file = Path(path)
        if file.is_symlink():
            value = {"kind": "symlink", "target": os.readlink(file)}
        elif file.is_file():
            digest = hashlib.sha256()
            with file.open("rb") as stream:
                for chunk in iter(lambda: stream.read(1024 * 1024), b""):
                    digest.update(chunk)
            value = {"kind": "file", "sha256": digest.hexdigest(), "mode": file.stat().st_mode & 0o777}
        else:
            value = {"kind": "missing"}
        state[path] = {"status": line[:2], **value}
    return state


def cmd_spec_start() -> None:
    """Фиксирует уже существующие изменения, чтобы повторный spec их не считал своими."""
    root = vault()
    root.mkdir(mode=0o700, parents=True, exist_ok=True)
    state = {"head": git("rev-parse", "--verify", "HEAD").strip(), "files": spec_nonfeature_state()}
    (root / "spec-start.json").write_text(json.dumps(state, ensure_ascii=False), encoding="utf-8")


def spec_start_state() -> dict | None:
    path = vault() / "spec-start.json"
    if not path.is_file():
        return None
    try:
        state = json.loads(path.read_text(encoding="utf-8"))
    except (ValueError, OSError) as exc:
        sys.exit(f"spec: не удалось прочитать исходное состояние: {exc}")
    if not isinstance(state, dict) or not re.fullmatch(r"[0-9a-f]{40,64}", str(state.get("head", ""))) or not isinstance(state.get("files"), dict):
        sys.exit("spec: повреждено исходное состояние шага")
    return state


def check_spec_head(state: dict) -> None:
    if git("rev-parse", "--verify", "HEAD").strip() != state["head"]:
        sys.exit("spec: агент изменил историю Git; коммиты делает шаг")


def committed_features() -> list[str]:
    return [p for p in git("ls-tree", "-r", "-z", "--name-only", "HEAD").split("\0") if p.endswith(".feature")]


def bdd_layout() -> dict:
    keys = ("features", "steps", "support", "fixtures", "integrations", "config", "readme")
    try:
        layout = json.loads(read("bdd-layout.json"))
    except ValueError as exc:
        sys.exit(f"bdd: некорректный bdd-layout.json: {exc}")
    if not isinstance(layout, dict) or set(layout) != set(keys):
        sys.exit("bdd: bdd-layout.json должен содержать поля " + ", ".join(keys))
    paths = list(layout.values())
    for path in paths:
        if (not isinstance(path, str) or not path.startswith("bdd/") or not inside(path)
                or posixpath.normpath(path) != path or "\\" in path):
            sys.exit(f"bdd: недопустимый путь в bdd-layout.json: {path!r}")
    if not layout["readme"].endswith(".md"):
        sys.exit("bdd: readme должен быть файлом Markdown")
    if len(set(paths)) != len(paths):
        sys.exit("bdd: пути структуры должны различаться")
    return layout


def cmd_bdd_layout() -> None:
    bdd_layout()


def cmd_bdd_layout_check() -> None:
    root = bdd_layout()["features"] + "/"
    paths = git("ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", "*.feature").split("\0")
    outside = [p for p in paths if p and (Path(p).exists() or Path(p).is_symlink()) and not p.startswith(root)]
    if outside:
        sys.exit("bdd: сценарии вне выбранного каталога: " + ", ".join(sorted(outside)))


def bdd_paths() -> list[str]:
    """Каталоги и файлы реализации BDD. После шага plan их копия лежит в хранилище: разработчик не может снять
    защиту, удалив или испортив bdd-paths.json в control-каталоге. Пустой список, если файла нет нигде."""
    kept = vault() / BDD_PATHS
    raw = (kept.read_text(encoding="utf-8") if kept.is_file() else read(BDD_PATHS)).strip()
    if not raw:
        return []
    try:
        paths = json.loads(raw)
    except ValueError as e:
        sys.exit(f"bdd: {BDD_PATHS} — не JSON ({e})")
    if not isinstance(paths, list) or not paths or not all(isinstance(p, str) and p.strip() for p in paths):
        sys.exit(f"bdd: {BDD_PATHS} должен быть непустым списком путей реализации BDD")
    out = []
    for path in paths:
        rel = path.strip().rstrip("/")
        if (not inside(rel) or posixpath.normpath(rel) != rel or "\\" in rel or rel in SHARED_ROOTS
                or rel.endswith(".feature") or MANIFEST.search(rel) or rel.startswith(SKILLS.rstrip("/"))):
            sys.exit(f"bdd: в {BDD_PATHS} недопустимый путь {path!r}: нужен отдельный каталог или файл реализации "
                     "BDD-шагов, а не корень репозитория, общий каталог кода или тестов, манифест зависимостей, "
                     "*.feature или скиллы")
        out.append(rel)
    return out


def defines_steps(path: str, text: str | None) -> bool:
    return (bool(STEP_SOURCE.search(path)) and bool(text) and len(text) <= STEP_DEF_MAX_BYTES
            and bool(STEP_DEF.search(text)))


def working_text(path: str) -> str | None:
    target = Path(path)
    if target.is_symlink() or not target.is_file() or target.stat().st_size > STEP_DEF_MAX_BYTES:
        return None
    return target.read_text(encoding="utf-8", errors="replace")


def is_bdd_impl(path: str, *texts: str | None, roots: list[str] | None = None) -> bool:
    """Файл реализации BDD: лежит в каталоге из bdd-paths.json или определяет шаги (до или после правки)."""
    if path.endswith(".feature") or MANIFEST.search(path):
        return False
    for root in bdd_paths() if roots is None else roots:
        if path == root or path.startswith(root + "/"):
            return True
    if STEP_DIRS.search(path):
        return True
    return any(defines_steps(path, text) for text in texts)


def bdd_impl_changes() -> list[str]:
    """Изменённые, новые и удалённые файлы реализации BDD относительно HEAD."""
    roots = bdd_paths()
    return [p for p in changed_paths() if is_bdd_impl(p, show("HEAD", p), working_text(p), roots=roots)]


def developer_protected(path: str, text: str | None, roots: list[str]) -> bool:
    return (path == "bdd" or path.startswith("bdd/") or path.endswith(".feature")
            or any(part == ".git" for part in Path(path).parts)
            or is_bdd_impl(path, text, roots=roots)
            or any(path == root or path.startswith(root + "/") for root in roots))


def developer_copy_state() -> tuple[Path, dict]:
    state = json.loads((vault() / "developer-copy.json").read_text(encoding="utf-8"))
    return Path(state["path"]), state["files"]


def file_signature(path: Path) -> dict:
    """Содержимое и бит исполнения: только их хранит Git. Групповые биты прав меняет ACL,
    которым шаг открывает копию отдельному пользователю разработчика, и их сравнивать нельзя."""
    return {"sha256": hashlib.sha256(path.read_bytes()).hexdigest(), "executable": bool(path.stat().st_mode & 0o100)}


# Допущения агентов для человека: их место в control-каталоге, оттуда publish переносит их в описание PR.
NOTES = "assumptions.md"
NOTES_MAX_BYTES = 64 << 10


def append_notes(text: str, source: str) -> None:
    text = text.strip()
    if not text:
        return
    existing = read(NOTES)
    if len(existing.encode("utf-8")) + len(text.encode("utf-8")) > NOTES_MAX_BYTES:
        print(f"{source}: {NOTES} слишком большой, допущения не перенесены", file=sys.stderr)
        return
    target = D / NOTES
    if target.is_symlink():
        target.unlink()
    target.write_text((existing.rstrip("\n") + "\n" if existing.strip() else "") + text + "\n", encoding="utf-8")


def cmd_rework(step: str, source: str) -> None:
    """Просит control plane вернуть задачу на более ранний шаг: причина из source попадёт
    в журнал задачи, и агент того шага её прочитает. Шаг после этого завершается с ошибкой."""
    reason = read(source).strip()
    if not step.strip() or not reason:
        sys.exit("rework: нужны шаг и непустая причина")
    data = reason.encode("utf-8")[:30 << 10].decode("utf-8", errors="ignore")
    target = D / "rework.json"
    target.unlink(missing_ok=True)
    target.write_text(json.dumps({"step": step.strip(), "reason": data}, ensure_ascii=False), encoding="utf-8")


def cmd_notes() -> None:
    """Переносит assumptions.md, который агент записал в корень рабочей копии, в control-каталог.
    Файл, который есть в базовой ветке, принадлежит проекту и остаётся на месте."""
    path = Path(NOTES)
    if not (path.is_file() or path.is_symlink()) or show(BASE, NOTES) is not None:
        return
    if not path.is_symlink() and path.stat().st_size <= NOTES_MAX_BYTES:
        append_notes(path.read_text(encoding="utf-8", errors="replace"), "notes")
    path.unlink()
    print(f"notes: {NOTES} из корня репозитория перенесён в control-каталог", file=sys.stderr)


def cmd_developer_copy() -> None:
    """Создаёт снимок без Git, сценариев и реализации BDD."""
    roots = bdd_paths()
    user = os.environ.get("M_FACTORY_DEVELOPER_USER", "")
    if user:
        try:
            account = pwd.getpwnam(user)
        except KeyError:
            sys.exit("developer: пользователь из M_FACTORY_DEVELOPER_USER не существует")
        if account.pw_uid == os.getuid():
            sys.exit("developer: пользователь разработчика должен отличаться от раннера")
    parent = Path("/tmp") if user else D.resolve().parent
    copy = Path(tempfile.mkdtemp(prefix="developer-", dir=parent))
    control = Path(tempfile.mkdtemp(prefix="developer-control-", dir=parent))
    files = {}
    try:
        for name in ("prompt.md", "requirements.md", "acceptance-criteria.md", "implementation-plan.md",
                     "feedback.md", "bdd-paths.json", "bdd-layout.json", "agents/developer.md", "prompts/rules.md", "usage.json"):
            source = D / name
            if source.is_file() and not source.is_symlink():
                target = control / name
                target.parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(source, target)
        for path in git("ls-files", "-z", "--cached", "--others", "--exclude-standard").split("\0"):
            if not path or not inside(path):
                continue
            source = Path(path)
            if source.is_symlink():
                continue
            if not source.is_file() or any(parent.is_symlink() for parent in source.parents if str(parent) != "."):
                continue
            if developer_protected(path, working_text(path), roots):
                continue
            target = copy / path
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(source, target)
            files[path] = file_signature(target)
        if user:
            usage = control / "usage.json"
            if not usage.exists():
                usage.write_text("{}", encoding="utf-8")
            notes = control / NOTES
            notes.write_text("", encoding="utf-8")
            subprocess.run(["setfacl", "-R", "-P", "-m", f"u:{user}:rwX", str(copy)], check=True)
            subprocess.run(["setfacl", "-R", "-P", "-m", f"u:{user}:rX", str(control)], check=True)
            subprocess.run(["setfacl", "-m", f"u:{user}:rw", str(usage), str(notes)], check=True)
        (vault() / "developer-copy.json").write_text(json.dumps({"path": str(copy), "control": str(control), "files": files}), encoding="utf-8")
    except BaseException:
        shutil.rmtree(copy, ignore_errors=True)
        shutil.rmtree(control, ignore_errors=True)
        raise
    print(copy)


def cmd_developer_control() -> None:
    state = json.loads((vault() / "developer-copy.json").read_text(encoding="utf-8"))
    print(state["control"])


def cmd_developer_apply() -> None:
    """Переносит только разрешённые изменения снимка, включая удаления."""
    copy, baseline = developer_copy_state()
    roots = bdd_paths()
    current = {}
    blocked = []
    sources = list(copy.rglob("*"))
    names = [source.relative_to(copy).as_posix() for source in sources]
    # Применяем итоговые .gitignore из копии, включая изменённые агентом,
    # и настройки исключений репозитория. Отслеживаемые файлы не пропускаем.
    ignored = set()
    if names:
        result = subprocess.run(["git", f"--work-tree={copy}", "check-ignore", "--no-index", "-z", "--stdin"],
                                input=b"\0".join(os.fsencode(name) for name in names) + b"\0",
                                capture_output=True)
        if result.returncode not in (0, 1):
            sys.exit("developer: не удалось проверить .gitignore")
        ignored = {os.fsdecode(name) for name in result.stdout.split(b"\0") if name}
    for source in sources:
        path = source.relative_to(copy).as_posix()
        installed = INSTALLED.search(path + ("/" if source.is_dir() else ""))
        if (path not in baseline and (path in ignored or installed)
                and not (source.is_symlink() and any(p.startswith(path + "/") for p in baseline))
                and not developer_protected(path, None, roots)):
            continue
        if source.is_symlink():
            blocked.append(path)
            for existing in baseline:
                if existing == path or existing.startswith(path + "/"):
                    current[existing] = baseline[existing]
            continue
        if not source.is_file():
            continue
        text = source.read_text(encoding="utf-8", errors="replace") if source.stat().st_size <= STEP_DEF_MAX_BYTES else None
        if not inside(path) or developer_protected(path, text, roots):
            blocked.append(path)
            if path in baseline:
                current[path] = baseline[path]
            continue
        current[path] = file_signature(source)
    for path in sorted(set(baseline) | set(current)):
        if baseline.get(path) == current.get(path):
            continue
        if path.startswith(SKILLS):
            blocked.append(path)
            continue
        target = Path(path)
        if any(parent.is_symlink() for parent in (target, *target.parents) if str(parent) != "."):
            sys.exit(f"developer: путь проходит через символическую ссылку: {path}")
        if path not in current:
            target.unlink(missing_ok=True)
        else:
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(copy / path, target)
    if blocked:
        # Пути видит только лог шага: замечание разработчику остаётся без подробностей.
        print("developer-apply: не перенесены защищённые или символические пути: " + ", ".join(sorted(set(blocked))[:20]),
              file=sys.stderr)
        add_guard([issue(len(guard()) + 1, "", "Разработчик создал защищённые или символические файлы; изменения не перенесены.", GENERIC_FIX)])


def cmd_developer_cleanup() -> None:
    state = vault() / "developer-copy.json"
    if state.is_file():
        data = json.loads(state.read_text(encoding="utf-8"))
        copy, _ = developer_copy_state()
        parents = {D.resolve().parent, Path("/tmp")}
        if copy.parent in parents and copy.name.startswith("developer-"):
            if copy.exists():
                shutil.rmtree(copy)
        control = Path(data["control"])
        if control.parent in parents and control.name.startswith("developer-control-"):
            usage = control / "usage.json"
            if usage.is_file() and not usage.is_symlink():
                shutil.copyfile(usage, D / "usage.json")
            notes = control / NOTES
            if notes.is_file() and not notes.is_symlink() and notes.stat().st_size <= NOTES_MAX_BYTES:
                append_notes(notes.read_text(encoding="utf-8", errors="replace"), "developer")
            if control.exists():
                shutil.rmtree(control)
        state.unlink(missing_ok=True)


# Назначения bdd-layout.json, которые занимает реализация BDD: её пишет и меняет только QA.
BDD_IMPL_KEYS = ("steps", "support", "fixtures", "integrations", "config")


def layout_bdd_paths(layout: dict) -> list[str]:
    """Пути реализации BDD из утверждённой структуры, в порядке назначений и без повторов.
    Манифест зависимостей в структуре не защищается: зависимости BDD подключает разработчик."""
    out = []
    for key in BDD_IMPL_KEYS:
        path = layout[key]
        if MANIFEST.search(path):
            print(f"plan: {key} в bdd-layout.json — манифест зависимостей {path}; он не входит в {BDD_PATHS}")
        elif path not in out:
            out.append(path)
    if not out:
        sys.exit("plan: в bdd-layout.json нет каталогов реализации BDD, кроме манифестов зависимостей")
    return out


def cmd_bdd_paths() -> None:
    """plan: определяет, где лежит реализация BDD; разработчику эти файлы менять нельзя.
    При утверждённой структуре (bdd-layout.json) шаг сам выводит bdd-paths.json из неё,
    иначе пути называет архитектор."""
    kept = vault() / BDD_PATHS
    kept.unlink(missing_ok=True)
    has_layout = (D / "bdd-layout.json").is_file()
    if has_layout:
        derived = layout_bdd_paths(bdd_layout())
        written = read(BDD_PATHS).strip()
        if written:
            try:
                same = json.loads(written) == derived
            except ValueError:
                same = False
            if not same:
                print(f"plan: {BDD_PATHS} архитектора заменён путями реализации из bdd-layout.json")
        # Ссылку на месте файла удаляем, а не пишем по ней.
        (D / BDD_PATHS).unlink(missing_ok=True)
        (D / BDD_PATHS).write_text(json.dumps(derived, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    elif not read(BDD_PATHS).strip():
        sys.exit(f"plan: архитектор не записал {BDD_PATHS} — список каталогов реализации BDD-тестов")
    paths = bdd_paths()
    # Каталог BDD не должен быть общим с модульными тестами: иначе шаг откатывал бы работу разработчика.
    shared = []
    for root in paths:
        # Пути утверждённой структуры находятся в выделенном модуле bdd/.
        # Файлы test_*.py в нём могут запускать BDD-сценарии, даже если они
        # не импортируют фреймворк непосредственно.
        if has_layout:
            continue
        listed = git("ls-files", "-z", "--", root).split("\0")
        shared += [f for f in listed if f and TEST_FILE.search(f) and not f.endswith(".feature")
                   and not STEP_DIRS.search(f) and not defines_steps(f, show("HEAD", f))]
    if shared:
        sys.exit(f"plan: каталоги из {BDD_PATHS} содержат модульные тесты, которые не относятся к BDD: "
                 + ", ".join(sorted(shared)[:10]) + ". Назовите отдельный каталог реализации BDD.")
    kept.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    shutil.copyfile(D / BDD_PATHS, kept)
    print(f"Реализация BDD: {', '.join(paths)}")


def cmd_bdd_draft() -> None:
    """Доработка сценариев после gate: прежние сценарии возвращаются в рабочую копию, чтобы BDD-агент их исправил."""
    bundle = read_chunks()
    shutil.rmtree(D / "bdd", ignore_errors=True)
    if bundle is None:
        return
    drop_chunks()
    for path, body in bundle["files"].items():
        write_feature(path, body)
    for path in bundle["deleted"]:
        Path(safe_rel(path)).unlink(missing_ok=True)
    print(f"прежние сценарии возвращены на доработку: {len(bundle['files'])}")


def cmd_bdd_pack() -> None:
    state = spec_start_state()
    if state is not None:
        check_spec_head(state)
    else:
        committed = [p for p in git("diff", "-z", "--no-renames", "--name-only", f"{BASE}...HEAD", "--", "*.feature").split("\0") if p]
        if committed:
            sys.exit("spec: BDD-агент сделал коммит со сценариями; коммиты делает шаг")
    paths = feature_changes()
    files, deleted = {}, []
    for path in paths:
        target = Path(safe_rel(path))
        if target.is_symlink():
            sys.exit(f"spec: сценарий {path} — символическая ссылка")
        if target.is_file():
            files[path] = target.read_text(encoding="utf-8", errors="replace")
        elif not target.exists() and show("HEAD", path) is not None:
            deleted.append(path)
    root = D / "bdd"
    shutil.rmtree(root, ignore_errors=True)
    root.mkdir(parents=True)
    for path, body in files.items():
        (root / path).parent.mkdir(parents=True, exist_ok=True)
        (root / path).write_text(body, encoding="utf-8")
    if deleted:
        (root / ".deleted").write_text("\n".join(sorted(deleted)) + "\n", encoding="utf-8")
    for path in paths:
        restore_base(path)
    print(f"сценарии перенесены из рабочей копии в control-каталог: изменено {len(files)}, удалено {len(deleted)}")


def cmd_bdd_lock() -> None:
    bundle = read_tree()
    (D / "bdd-checksum").write_text(bundle_checksum(bundle) + "\n")
    (D / "bdd-commit").write_text(git("rev-parse", "HEAD").strip() + "\n")
    write_chunks(bundle)
    print(f"BDD заблокированы, sha256 {read('bdd-checksum')[:16]}, файлов {len(bundle['files'])}")


def cmd_bdd_resume() -> None:
    """После gate: сверяет сценарии с суммой, утверждённой человеком, и прячет их от последующих шагов."""
    bundle = read_chunks()
    if bundle is None:
        sys.exit("bdd-resume: нет сценариев (bdd-bundle-N.b64); сначала должен выполниться шаг spec. "
                 "Задача, вставшая на gate в старой версии фабрики, вернётся на spec кнопкой «Вернуть на доработку».")
    verify(bundle, "gate")
    if feature_changes():
        sys.exit("bdd-resume: в рабочей копии есть изменения *.feature; сценарии живут только в хранилище")
    stash(bundle)
    (D / "bdd-commit").write_text(git("rev-parse", "HEAD").strip() + "\n")
    print(f"BDD сверены с утверждёнными (sha256 {approved_sum()[:16]}) и спрятаны от разработчика")


def cmd_bdd_hide() -> None:
    bundle = sealed()
    for path in [*bundle["files"], *bundle["deleted"]]:
        restore_base(path)
    for path in feature_changes():
        restore_base(path)
    # Скрываем также сценарии, уже присутствующие в HEAD: restore_base выше
    # возвращает именно их, а не убирает из рабочей копии.
    for path in committed_features():
        target = Path(safe_rel(path))
        if any(parent.is_symlink() for parent in target.parents if str(parent) not in ("", ".")):
            sys.exit(f"bdd: путь сценария {path!r} проходит через символическую ссылку")
        if target.is_file() or target.is_symlink():
            target.unlink()
    drop_control_copies()


def cmd_bdd_checkpoint() -> None:
    """В конце неудачного шага вернуть утверждённый бандл для checkpoint раннера."""
    if not (vault() / "bundle.json").is_file():
        return
    bundle = sealed()
    write_chunks(bundle)
    for name in ("bdd-review.md", "bdd-summary.md"):
        source = vault() / name
        if source.is_file():
            shutil.copyfile(source, D / name)


def cmd_bdd_expose() -> None:
    bundle = sealed()
    expose(bundle)
    for name in ("bdd-review.md", "bdd-summary.md"):
        if (vault() / name).is_file():
            shutil.copyfile(vault() / name, D / name)


def expose(bundle: dict) -> list[str]:
    """Приводит *.feature рабочей копии к утверждённым; возвращает пути, которые пришлось исправить."""
    fixed = []
    for path, body in bundle["files"].items():
        target = Path(path)
        if not (target.is_file() and not target.is_symlink() and target.read_text(encoding="utf-8", errors="replace") == body):
            write_feature(path, body)
            fixed.append(path)
    for path in bundle["deleted"]:
        if Path(path).exists() or Path(path).is_symlink():
            Path(path).unlink()
            fixed.append(path)
    return fixed


def cmd_bdd_restore(role: str = "") -> None:
    bundle = sealed()
    if role == "developer":
        # Разработчик не трогает ни сценарии, ни их реализацию: её пишет и чинит QA.
        # Удаление отслеживаемых сценариев — штатная часть bdd-hide, а не
        # изменение агента. Любые появившиеся сценарии возвращаются отдельно.
        changed = [p for p in feature_changes() if Path(p).exists() or Path(p).is_symlink()]
        for path in changed:
            restore_base(path)
        for path in committed_features():
            restore_base(path)
        impl = bdd_impl_changes()
        for path in impl:
            restore_base(path)
        if impl:
            # Пути реализации шагов не раскрывают сценарии, а без них разработчик повторял бы ту же правку.
            add_guard([issue(len(guard()) + 1, ", ".join(impl[:20]),
                             "Изменены файлы реализации BDD-тестов, которые пишет QA; шаг вернул их.",
                             "Не меняйте эти файлы. Нужный вам код и модульные тесты держите в других файлах; "
                             "если ваше изменение API ломает шаги BDD, опишите это в итоговом сообщении — их обновит QA.")])
    elif role == "qa":
        approved = {*bundle["files"], *bundle["deleted"]}
        changed = expose(bundle)
        for path in feature_changes():
            if path not in approved:
                restore_base(path)
                changed.append(path)
    else:
        sys.exit("bdd-restore: ожидается роль developer или qa")
    # Сценарии не должны попасть ни в один коммит попытки, даже если агент подготовил их в индексе.
    git("reset", "--quiet", "HEAD", "--", ":(glob)**/*.feature", check=False)
    if not changed:
        return
    # Замечание идёт разработчику: без путей и без текстов сценариев.
    add_guard([issue(len(guard()) + 1, "", "Защищённые файлы приёмки были изменены; шаг вернул их.", GENERIC_FIX)])
    print(f"bdd-restore {role}: возвращены защищённые файлы: {len(changed)}")


def cmd_bdd_check() -> None:
    bundle = sealed()
    approved = {*bundle["files"], *bundle["deleted"]}
    bad = []
    for path, body in bundle["files"].items():
        target = Path(path)
        if not (target.is_file() and not target.is_symlink() and target.read_text(encoding="utf-8", errors="replace") == body):
            bad.append(path)
    bad += [p for p in bundle["deleted"] if Path(p).exists()]
    bad += [p for p in feature_changes() if p not in approved]
    committed = git("diff", "-z", "--no-renames", "--name-only", f"{read('bdd-commit').strip() or BASE}..HEAD", "--", "*.feature")
    bad += [p for p in committed.split("\0") if p]
    if bad:
        sys.exit(f"bdd-check: сценарии отличаются от утверждённых (sha256 {approved_sum()[:16]}): {len(set(bad))} файл(ов)")
    print(f"BDD не менялись после утверждения (sha256 {approved_sum()[:16]})")


def cmd_bdd_publish() -> None:
    """Утверждённые сценарии попадают в ветку одним отдельным коммитом после фазы разработки."""
    bundle = sealed()
    paths = [*bundle["files"], *bundle["deleted"]]
    expose(bundle)
    if paths:
        git("add", "-A", "--", *paths)
    if subprocess.run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
        git("commit", "--quiet", "--no-verify", "-m", "test(bdd): утверждённые сценарии")
    drop_control_copies()
    print(f"утверждённые сценарии добавлены в ветку: {len(paths)}")


def load_questions() -> list[dict]:
    """Вопросы аналитика из questions.json; для старого формата — из questions.md."""
    raw = read("questions.json").strip()
    if raw:
        try:
            data = json.loads(raw)
        except ValueError as e:
            sys.exit(f"spec: questions.json — не JSON ({e}); аналитик должен записать список вопросов")
        if not isinstance(data, list):
            sys.exit("spec: questions.json должен быть списком вопросов")
        questions = []
        for n, item in enumerate(data, 1):
            if not isinstance(item, dict) or not str(item.get("question", "")).strip():
                sys.exit(f"spec: в questions.json вопрос {n} без текста")
            options = [str(o).strip() for o in item.get("options") or [] if str(o).strip()]
            questions.append({"id": str(item.get("id") or f"Q-{n}").strip(), "question": str(item["question"]).strip(),
                              "options": options})
        return questions
    questions, current = [], None
    for line in read("questions.md").splitlines():
        head = re.match(r"^\s*[-*]\s+\*\*(Q-\d+)\.?\*\*\.?\s*(.*)$", line)
        if head:
            current = {"id": head.group(1), "question": head.group(2).strip(), "options": []}
            questions.append(current)
        elif current and re.match(r"^\s{2,}[-*]\s+", line):
            current["options"].append(re.sub(r"^\s+[-*]\s+", "", line).strip())
    return questions


GIVEN = re.compile(r"^\s*(Допустим|Дано|Пусть|Given)\b")
AND = re.compile(r"^\s*(И|А|Но|And|But|\*)\s")


def spaced_givens(body: str) -> str:
    """Для показа на gate: пустая строка после блока «Допустим» (с его «И»/«Но»). Файл не меняется."""
    out, in_given = [], False
    for line in body.splitlines():
        if in_given and line.strip() and not AND.match(line):
            if out and out[-1].strip():
                out.append("")
            in_given = False
        if GIVEN.match(line):
            in_given = True
        elif not line.strip():
            in_given = False
        out.append(line)
    return "\n".join(out)


def cmd_review_md() -> None:
    """Текст gate — только BDD-сценарии: feature-файлы, изменённые задачей, целиком.

    Вопросы аналитика gate показывает сам (questions.json), а контрольную сумму и сценарии
    переносит через паузу gate.keep (bdd-checksum, bdd-bundle-N.b64)."""
    if not read("bdd-checksum").strip():
        sys.exit("review-md: сначала выполните bdd-lock")
    questions = load_questions()
    # Gate показывает поле ответа на каждый вопрос из questions.json.
    if questions:
        (D / "questions.json").write_text(json.dumps(questions, ensure_ascii=False, indent=2), encoding="utf-8")
    else:
        (D / "questions.json").unlink(missing_ok=True)
    bundle = read_tree()
    parts = []
    for path in sorted([*bundle["files"], *bundle["deleted"]]):
        if path in bundle["files"]:
            parts += [f"# {path}", "", spaced_givens(bundle["files"][path].rstrip()), ""]
        else:
            parts += [f"# Удалён файл {path}", ""]
    text = "\n".join(parts) if parts else "(сценарии не изменены)\n"
    if len(text.encode()) > 60_000:
        text = text.encode()[:60_000].decode(errors="ignore") + "\n[... обрезано; остальное смотрите в ветке ...]\n"
    (D / "bdd-review.md").write_text(text, encoding="utf-8")


# Кэши, которые оставляют запуски тестов и импортов: это не правки агента, их можно удалить.
CACHE = re.compile(r"(^|/)(__pycache__|\.pytest_cache|\.mypy_cache|\.ruff_cache|[^/]+\.egg-info)/|\.py[co]$|(^|/)\.coverage$")
# Установленные зависимости: тоже не правки, но тестам они нужны, поэтому их только не замечают.
# Документация: то, что может менять шаг docs. Инструкции агентов и скиллы документацией не считаются.
DOC_FILE = re.compile(r"(^|/)(docs?|documentation|wiki|adr)/|\.(md|mdx|rst|adoc|txt)$|(^|/)(README|CHANGELOG)[^/]*$", re.I)
DOC_PROTECTED = re.compile(r"^\.agents/|^\.claude/|(^|/)(AGENTS|CLAUDE)\.md$|\.feature$")
INSTALLED = re.compile(r"(^|/)(node_modules|\.gradle|\.venv(?:-[^/]+)?|venv(?:-[^/]+)?)/")


def changed_paths() -> list[str]:
    """Изменённые и новые файлы рабочей копии относительно HEAD. Новые кэши удаляются, а новые
    установленные зависимости пропускаются; ни те ни другие правками не считаются."""
    status = git("status", "--porcelain", "-z", "--untracked-files=all", "--no-renames").split("\0")
    paths = set()
    for line in status:
        if not line:
            continue
        path = line[3:]
        if line.startswith("??") and CACHE.search(path):
            Path(path).unlink(missing_ok=True)
            continue
        if line.startswith("??") and INSTALLED.search(path):
            continue
        paths.add(path)
    return sorted(paths)


def cmd_spec_check() -> None:
    state = spec_start_state()
    if state is not None:
        check_spec_head(state)
        before, after = state["files"], spec_nonfeature_state()
        stray = sorted(path for path in set(before) | set(after) if before.get(path) != after.get(path))
        if stray:
            sys.exit("spec: разрешены только *.feature, изменены " + ", ".join(stray))
        return
    committed = git("diff", "-z", "--name-only", "--no-renames", f"{BASE}...HEAD").split("\0")
    stray = sorted({p for p in committed + changed_paths() if p and not p.endswith(".feature")})
    if stray:
        sys.exit("spec: разрешены только *.feature, изменены " + ", ".join(stray))


# ---------------------------------------------------------------------------
# Защита от утечки сценариев в план и в замечания для разработчика.
# ---------------------------------------------------------------------------
KEYWORD = r"(?:Given|When|Then|Допустим|Дано|Пусть|Когда|Тогда)"
LEAK_STRICT = re.compile(r"^\W*(?:Given|When|Then)\b|^\W*(?:Scenario Outline|Scenario|Feature|Background|Examples|"
                         r"Сценарий|Структура сценария|Функционал|Предыстория|Примеры)\s*:")
LEAK_BROAD = re.compile(r"^\W*(?:Given|When|Then|And|But|Допустим|Дано|Пусть|Когда|Тогда)\b|"
                        r"^\W*(?:Scenario Outline|Scenario|Feature|Background|Examples|"
                        r"Сценарий|Структура сценария|Функционал|Предыстория|Примеры)\s*:")
SEVERAL_KEYWORDS = re.compile(rf"\b{KEYWORD}\b.*\b{KEYWORD}\b")
FEATURE_REF = re.compile(r"\.feature\b")
STEP_LINE = re.compile(r"^\s*(?:Допустим|Дано|Пусть|Когда|Тогда|И|Но|А|Given|When|Then|And|But|\*)\s+(.+?)\s*$")
NAME_LINE = re.compile(r"^\s*(?:Структура сценария|Сценарий|Функционал|Scenario Outline|Scenario|Feature)\s*:\s*(.+?)\s*$")
MIN_NAME, MIN_STEP = 10, 30


def squash(text: str) -> str:
    return re.sub(r"\s+", " ", re.sub(r"[«»\"'`]", "", text)).strip().casefold()


def scenario_phrases(bundle: dict) -> list[str]:
    """Имена сценариев и тексты шагов утверждённых сценариев, достаточно длинные, чтобы совпасть случайно было трудно."""
    phrases = set()
    for body in bundle["files"].values():
        for line in body.splitlines():
            for rx, least in ((NAME_LINE, MIN_NAME), (STEP_LINE, MIN_STEP)):
                m = rx.match(line)
                if m and len(squash(m.group(1))) >= least:
                    phrases.add(squash(m.group(1)))
    return sorted(phrases)


def leaks(line: str, phrases: list[str], broad: bool) -> bool:
    """Строка похожа на Gherkin, ссылается на *.feature или повторяет сценарий из хранилища."""
    if FEATURE_REF.search(line) or (LEAK_BROAD if broad else LEAK_STRICT).search(line):
        return True
    if broad and SEVERAL_KEYWORDS.search(line):
        return True
    flat = squash(line)
    return any(phrase in flat for phrase in phrases)


def cmd_plan_check() -> None:
    """В плане для разработчика нет текстов и имён сценариев: допустимы только ID требований и критерии приёмки."""
    plan = read("implementation-plan.md")
    if not plan.strip():
        sys.exit("plan: архитектор не записал implementation-plan.md")
    phrases = scenario_phrases(sealed())
    found = [(n, line.strip()) for n, line in enumerate(plan.splitlines(), 1) if leaks(line, phrases, broad=False)]
    if found:
        shown = "\n".join(f"  строка {n}: {text[:120]}" for n, text in found[:10])
        sys.exit("plan: implementation-plan.md цитирует или пересказывает BDD-сценарии (строки Given/When/Then, имена "
                 "сценариев, шаги, ссылки на *.feature). Разработчик не должен их видеть: опирайтесь на ID требований "
                 f"и критерии приёмки (REQ-1, AC-1). Найдено строк: {len(found)}\n{shown}")
    print("План не содержит текстов и имён сценариев")


HIDDEN = "[строки со сценариями скрыты фильтром]"


def scrub(text: str, phrases: list[str]) -> tuple[str, int]:
    """Заменяет строки с утечками. Замечание «- **ID** […]» остаётся с идентификатором, чтобы его не потерять."""
    out, hidden, previous_hidden = [], 0, False
    for line in text.splitlines():
        if not leaks(line, phrases, broad=True):
            out.append(line)
            previous_hidden = False
            continue
        hidden += 1
        head = re.match(r"^(\s*-\s+\*\*[^*]+\*\*(?:\s+\[[^\]]*\])?)", line)
        if head:
            out.append(f"{head.group(1)}: текст скрыт фильтром, он ссылался на закрытые материалы приёмки. "
                       "Сверьте с требованиями и критериями приёмки, что именно не выполнено по этому пункту.")
            previous_hidden = False
        elif not previous_hidden:
            out.append(HIDDEN)
            previous_hidden = True
    return "\n".join(out) + ("\n" if text.endswith("\n") else ""), hidden


def cmd_feedback_filter() -> None:
    text = read("feedback.md")
    if not text:
        return
    cleaned, hidden = scrub(text, scenario_phrases(sealed()))
    if hidden:
        (D / "feedback.md").write_text(cleaned, encoding="utf-8")
        with open(D / "iterations.md", "a", encoding="utf-8") as f:
            f.write(f"- фильтр скрыл в feedback.md строк со сценариями: {hidden}\n")
    print(f"feedback-filter: скрыто строк: {hidden}")



def cmd_plan_skills() -> None:
    """Передаёт разработчику проверенные пути к скиллам вместе с выбором архитектора."""
    try:
        packages = json.loads(read("dependencies.json"))
    except ValueError as exc:
        sys.exit(f"plan: ожидается dependencies.json со списком библиотек или [] ({exc})")
    if not isinstance(packages, list):
        sys.exit("plan: dependencies.json должен содержать список библиотек")

    changed = changed_paths()
    skills = set()
    lines = ["", "## Зависимости", ""]
    fields = ("package", "version", "purpose", "skill")
    for i, item in enumerate(packages, 1):
        if not isinstance(item, dict) or not all(isinstance(item.get(k), str) and item[k].strip() for k in fields):
            sys.exit(f"plan: запись {i} в dependencies.json должна содержать {', '.join(fields)}")
        package, version, purpose, path = (item[k].strip() for k in fields)
        match = SKILL_PATH.fullmatch(path)
        if not match:
            sys.exit(f"plan: неверный путь к скиллу для {package}: {path}")
        skill = Path(path)
        if any(p.is_symlink() for p in (skill, *skill.parents)) or not skill.is_file():
            sys.exit(f"plan: для {package} нужен обычный файл {path}")
        if path not in changed and show("HEAD", path) is None:
            sys.exit(f"plan: {path} не попадёт в коммит, проверьте .gitignore")
        # Существующие скиллы могут содержать дополнительные поля front matter.
        header, _, instructions = skill.read_text(encoding="utf-8").partition("\n---\n")
        if (not header.startswith("---\n") or not instructions.strip()
                or not re.search(rf"^name: *{match.group(1)} *$", header, re.M)
                or not re.search(r"^description: *\S", header, re.M)):
            sys.exit(f"plan: проверьте name, description и инструкции в {path}")
        skills.add(path)
        lines.append(f"- `{package}` (версия `{version}`) — {purpose}. Скилл `{path}`.")
    if not packages:
        lines.append("Для задачи достаточно стандартной библиотеки.")

    stray = [p for p in changed if p not in skills or show("HEAD", p) is not None]
    if stray:
        sys.exit("plan: можно только создавать указанные в dependencies.json скиллы. Проверьте " + ", ".join(stray))
    if changed:
        git("add", "--", *changed)
        git("commit", "--quiet", "--no-verify", "-m", "docs: скиллы выбранных библиотек")
    with (D / "implementation-plan.md").open("a", encoding="utf-8") as plan:
        plan.write("\n" + "\n".join(lines) + "\n")
    print(f"План готов. Библиотек: {len(packages)}, новых скиллов: {len(changed)}")


def cmd_scope(role: str) -> None:
    """Возвращает изменения скиллов архитектора и записывает замечание в guard.json."""
    if role == "developer":
        stray = [p for p in changed_paths() if p.startswith(SKILLS)]
        why = ("Разработчик изменил скиллы архитектора; шаг вернул изменения.",
               "Используйте скиллы из плана, не изменяя их.")
    elif role == "qa":
        # Пути тестов и production-кода различаются между проектами. Их проверяет ревьюер.
        stray = [p for p in changed_paths() if p.startswith(SKILLS)]
        why = ("QA изменил скиллы архитектора; шаг вернул изменения.",
               "Используйте скиллы из плана, не изменяя их.")
    elif role == "documenter":
        stray = [p for p in changed_paths() if DOC_PROTECTED.search(p) or not DOC_FILE.search(p)]
        why = None
    else:
        sys.exit(f"scope: неизвестная роль {role!r}")
    if not stray:
        return
    for path in stray:
        if show("HEAD", path) is None:
            git("reset", "--quiet", "HEAD", "--", path)
            Path(path).unlink(missing_ok=True)
        else:
            git("checkout", "HEAD", "--", path)
    if why:  # guard.json читает только judge в цикле develop; шаг docs его не заполняет
        add_guard([issue(len(guard()) + 1, ", ".join(stray), *why)])
    print(f"scope {role}: возвращены {', '.join(stray)}")


def guard_entries(approved: str) -> list[tuple[str, str, str]]:
    """Изменения после утверждения сценариев: (статус, старый путь, новый путь). Перенос файла распознаётся
    как переименование (R), а не как удаление и добавление, чтобы перенесённый тест сравнивался со своей
    прежней версией."""
    out = git("diff", "-z", "--name-status", "-M", f"{approved}..HEAD").split("\0")
    entries, i = [], 0
    while i < len(out) and out[i]:
        status = out[i]
        if status[0] in "RC":
            entries.append((status[0], out[i + 1], out[i + 2]))
            i += 3
        else:
            entries.append((status[0], out[i + 1], out[i + 1]))
            i += 2
    return entries


# Имя файла, которое тестовый раннер собирает. Каталог tests/ сам по себе тестом файл не делает: переименование
# tests/test_x.py в tests/x.py выключает тест.
TEST_NAME = re.compile(r"(^|/)(test_[^/]*\.py|[^/]*_test\.(py|go)|[^/]*Tests?\.java|[^/]*IT\.java|"
                       r"[^/]*\.(test|spec)\.[^/]+|conftest\.py)$")
# Проверки, которые ничего не проверяют, и строки-комментарии не считаются: ими нельзя «компенсировать» удалённые.
TRIVIAL_ASSERT = re.compile(r"\bassert\s*\(?\s*(?:True|true|1)\s*\)?\s*(?:;|$)|\bexpect\(\s*(?:true|1)\s*\)", re.M)
COMMENT_LINE = re.compile(r"^\s*(?:#|//|\*|/\*).*$", re.M)


def count(rx: re.Pattern, text: str) -> int:
    code = COMMENT_LINE.sub("", text)
    if rx is ASSERTS:
        code = TRIVIAL_ASSERT.sub("", code)
    return len(rx.findall(code))


def weakened(old: str, new: str) -> list[tuple[str, str, str]]:
    """Ослабления одного файла: (вид, описание, исправление); вид — cases, asserts или skips."""
    found = []
    for kind, label, rx, worse in (("cases", "тест-кейсов", TEST_CASES, lambda o, n: n < o),
                                   ("asserts", "проверок (assert)", ASSERTS, lambda o, n: n < o),
                                   ("skips", "маркеров пропуска", SKIPS, lambda o, n: n > o)):
        o, n = count(rx, old), count(rx, new)
        if worse(o, n):
            found.append((kind, f"Число {label} изменилось с {o} до {n}.", f"Верните прежнее число {label}."))
    return found


def cmd_guard() -> None:
    approved = read("bdd-commit").strip()
    found = []
    roots = bdd_paths()
    # Реализацию BDD QA может переносить и делить между файлами. Меньше проверок или тест-кейсов в одном файле
    # шагов (или удалённый файл шагов) — не ошибка, если их не стало меньше во всей изменённой реализации BDD.
    pool = {"asserts": [0, 0], "cases": [0, 0]}
    deferred = []
    for status, before_path, path in guard_entries(approved):
        if path.endswith(".feature") or before_path.endswith(".feature"):
            continue
        old = show(approved, before_path) or "" if status != "A" else ""
        new = show("HEAD", path) or "" if status != "D" else ""
        shown = path if before_path == path else f"{before_path} -> {path}"
        if CONFIG.search(path) and status != "D":
            before, after = sorted(SELECTION.findall(old)), sorted(SELECTION.findall(new))
            if after != before and len(after) >= len(before):
                found.append((shown, "Изменены настройки выбора тестов.", "Отмените изменение выбора тестов."))
                continue
        old_impl = status != "A" and is_bdd_impl(before_path, old, roots=roots)
        # Новый файл попадает в реализацию BDD, только если сам определяет шаги: файл-«довесок» с проверками в
        # каталоге шагов ничего не компенсирует.
        new_impl = status != "D" and (defines_steps(path, new) if status in ("A", "C") else is_bdd_impl(path, new, roots=roots))
        old_test = status != "A" and (old_impl or bool(TEST_FILE.search(before_path)))
        new_test = status != "D" and (new_impl or bool(TEST_NAME.search(path))
                                      or (bool(TEST_FILE.search(path)) and posixpath.basename(path) == posixpath.basename(before_path)))
        if status == "R" and old_test and not new_test:
            # Перенос теста в имя, которое раннер не собирает, выключает тест так же, как удаление.
            status, new, new_impl = "D", "", False
        if not old_test and not new_test:
            continue
        for kind in pool:
            rx = ASSERTS if kind == "asserts" else TEST_CASES
            pool[kind][0] += count(rx, old) if old_impl else 0
            pool[kind][1] += count(rx, new) if new_impl else 0
        if status == "D":
            if old_impl:
                deferred.append(("any", shown, "Удалён файл реализации BDD.",
                                 "Восстановите файл или перенесите его проверки в другие файлы реализации BDD."))
            else:
                found.append((shown, "Удалён файл тестов (или переименован так, что раннер его не соберёт).",
                              "Восстановите его под прежним именем."))
        elif status in ("A", "C"):
            if SKIPS.search(new):
                found.append((shown, "Новый файл тестов пропускает или игнорирует тесты.", "Уберите пропуск."))
        else:
            for kind, d, f in weakened(old, new):
                if kind != "skips" and old_impl and new_impl:
                    deferred.append((kind, shown, d, f))
                else:
                    found.append((shown, d, f))
    shrunk = {kind for kind, (before, after) in pool.items() if after < before}
    for kind, p, d, f in deferred:
        hit = shrunk if kind == "any" else shrunk & {kind}
        if hit:
            totals = "; ".join(f"{'проверок' if k == 'asserts' else 'тест-кейсов'} {pool[k][0]} -> {pool[k][1]}" for k in sorted(hit))
            found.append((p, f"{d} Во всей изменённой реализации BDD стало меньше: {totals}.", f))
    base = len(guard())
    add_guard([issue(base + i + 1, p, d, f) for i, (p, d, f) in enumerate(found)])


def cmd_judge(name: str, tests_exit: str) -> None:
    """Выход 0, если NAME утвердил; иначе записать feedback.md и выйти с кодом 1."""
    try:
        verdict = json.loads(read(f"{name}.json"))
        status, issues = verdict["status"], list(verdict.get("issues") or [])
        if status not in ("APPROVED", "CHANGES_REQUIRED"):
            raise ValueError(f"status {status!r}")
    except (ValueError, KeyError, TypeError) as e:
        verdict, status = {"summary": f"{name}.json отсутствует или некорректен ({e})"}, "INVALID"
        issues = [{"id": f"{name.upper()}-INVALID", "severity": "BLOCKER", "blocking": True, "file": "", "line": None,
                   "description": f"{name} не записал корректный вердикт", "rationale": "Отсутствие вердикта никогда не означает утверждения.",
                   "fix": "Запустите ревью снова."}]
    if name == "qa":
        issues = guard() + issues
        if tests_exit != "0":
            issues.insert(0, {"id": "QA-TESTS", "severity": "BLOCKER", "blocking": True, "file": "", "line": None,
                              "description": f"Обязательные тесты упали (код выхода {tests_exit}).",
                              "rationale": "Падающие тесты блокируют утверждение.", "fix": "Смотрите test-results.txt."})
    blocking = [i for i in issues if i.get("blocking") or i.get("severity") in BLOCKING]
    approved = status == "APPROVED" and not blocking
    print(f"{name}: {'APPROVED' if approved else 'CHANGES_REQUIRED'}" +
          (f" (модель ответила {status})" if status != ("APPROVED" if approved else "CHANGES_REQUIRED") else "") +
          f", блокирующих замечаний: {len(blocking)}")
    if approved:
        return
    lines = [f"# Замечания от {name}", "", verdict.get("summary", ""), ""]
    for i in issues:
        loc = f"{i.get('file', '')}:{i['line']}" if i.get("line") else i.get("file", "")
        lines.append(f"- **{i.get('id')}** [{i.get('severity')}{', блокирующее' if i.get('blocking') else ''}] {loc}: "
                     f"{i.get('description')} Исправление: {i.get('fix')}")
    if name == "qa" and tests_exit != "0":
        lines += ["", "## Вывод тестов (последняя часть)", "", "```", read("test-results.txt")[-6000:], "```"]
    (D / "feedback.md").write_text("\n".join(lines) + "\n", encoding="utf-8")
    with open(D / "iterations.md", "a", encoding="utf-8") as f:
        f.write(f"- {name} запросил изменения, блокирующих замечаний: {len(blocking)}\n")
    sys.exit(1)


def cmd_accept() -> None:
    head = git("rev-parse", "HEAD").strip()
    summary = "QA и независимое ревью утвердили коммит " + head[:8] + "."
    (D / "review.json").write_text(json.dumps({"verdict": "accepted", "summary": summary, "findings": []}, indent=2))
    (D / "result.md").write_text(f"{summary}\n\n{read('iterations.md')}", encoding="utf-8")


def cmd_exhausted(max_attempts: str) -> None:
    findings = [{"file": "", "line": 0, "unambiguous": False, "text": line.strip("- ").strip()}
                for line in read("feedback.md").splitlines() if line.startswith("- ")][:30]
    summary = f"Нет утверждения после попыток разработки: {max_attempts}; решает человек."
    (D / "review.json").write_text(json.dumps({"verdict": "human_decision_needed", "summary": summary,
                                               "findings": findings or [{"file": "", "line": 0, "unambiguous": False,
                                                                         "text": summary}]}, indent=2))
    (D / "result.md").write_text(f"{summary}\n\n{read('iterations.md')}\n{read('feedback.md')}", encoding="utf-8")


def cmd_clean() -> None:
    """Удаляет новые кэши (CACHE), чтобы проверки шагов их не видели."""
    changed_paths()


def main() -> None:
    if len(sys.argv) < 2:
        sys.exit(__doc__)
    cmd, args = sys.argv[1], sys.argv[2:]
    commands = {"bdd-draft": cmd_bdd_draft, "bdd-pack": cmd_bdd_pack, "bdd-lock": cmd_bdd_lock,
                "bdd-resume": cmd_bdd_resume, "bdd-hide": cmd_bdd_hide, "bdd-checkpoint": cmd_bdd_checkpoint, "bdd-expose": cmd_bdd_expose,
                "bdd-restore": cmd_bdd_restore, "bdd-check": cmd_bdd_check, "bdd-publish": cmd_bdd_publish,
                "spec-start": cmd_spec_start, "spec-check": cmd_spec_check, "review-md": cmd_review_md, "plan-check": cmd_plan_check,
                "bdd-paths": cmd_bdd_paths,
                "developer-copy": cmd_developer_copy,
                "developer-control": cmd_developer_control,
                "developer-apply": cmd_developer_apply,
                "developer-cleanup": cmd_developer_cleanup,
                "bdd-layout": cmd_bdd_layout,
                "bdd-layout-check": cmd_bdd_layout_check,
                "feedback-filter": cmd_feedback_filter, "plan-skills": cmd_plan_skills,
                "guard": cmd_guard, "judge": cmd_judge, "accept": cmd_accept,
                "exhausted": cmd_exhausted, "clean": cmd_clean, "scope": cmd_scope,
                "notes": cmd_notes, "rework": cmd_rework}
    if cmd not in commands:
        sys.exit(__doc__)
    commands[cmd](*args)


if __name__ == "__main__":
    main()
