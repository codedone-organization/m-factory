#!/usr/bin/env python3
"""Первоначальная настройка локальной фабрики."""
import getpass
import json
import os
from pathlib import Path
import re
import shlex
import shutil
import subprocess
import sys

ROOT = Path(__file__).resolve().parent.parent
DEFAULT = ROOT.parent / "ai-factory"
POINTER = ROOT / ".m-factory" / "ai-factory-path"


def prompt(label, default=""):
    print(f"{label}" + (f" [{default}]" if default else "") + ": ", end="", file=sys.stderr, flush=True)
    value = input().strip()
    return value or default


def secret(label):
    value = getpass.getpass(label + ": ")
    if not value:
        raise ValueError("Токен не может быть пустым")
    return value


def save_pointer(path):
    POINTER.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    temp = POINTER.with_name(POINTER.name + ".tmp")
    temp.write_text(str(path) + "\n")
    os.chmod(temp, 0o600)
    temp.replace(POINTER)


def setup():
    if POINTER.is_file():
        path = Path(POINTER.read_text().strip())
        if not (path / "config.yaml").is_file():
            raise ValueError(f"Конфигурация не найдена в {path}")
        return path
    if (DEFAULT / "config.yaml").is_file() and (DEFAULT / ".m-factory" / "gitea-credentials.env").is_file():
        save_pointer(DEFAULT)
        return DEFAULT
    if not sys.stdin.isatty():
        raise ValueError("Первоначальная настройка требует интерактивного терминала")
    path = Path(prompt("Каталог AI Factory", str(DEFAULT))).expanduser().resolve()
    if path.exists() and (not path.is_dir() or any(path.iterdir())):
        raise ValueError(f"Каталог {path} уже существует и не пуст")
    forge = prompt("Хостинг (github/gitea)", "github").lower()
    if forge not in ("github", "gitea"):
        raise ValueError("Поддерживаются github и gitea")
    url = prompt("Адрес Gitea", "http://localhost:3000") if forge == "gitea" else "https://github.com"
    handle = prompt("Имя аккаунта раннера")
    repo = prompt("Репозиторий (владелец/имя)")
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]*", handle) or not re.fullmatch(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", repo) or ".." in repo:
        raise ValueError("Некорректное имя аккаунта или репозитория")
    runner_token = secret("Токен аккаунта раннера")
    merger_token = secret("Токен аккаунта для merge")
    single = prompt("Один аккаунт для раннера и merge? Только для тестового репозитория (да/нет)", "нет").lower() in ("да", "yes", "y")
    path.mkdir(parents=True, exist_ok=True)
    subprocess.run([str(ROOT / "bin/m-factory"), "init", "--login", str(path)], check=True, stdout=sys.stderr)
    operator = subprocess.run([str(ROOT / "bin/m-factory"), "token", "create", "admin", "--config", str(path / "config.yaml")], check=True, capture_output=True, text=True).stdout.strip()
    operator_path = path / ".m-factory/operator.token"
    fd = os.open(operator_path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w") as f:
        f.write(operator + "\n")
    print(f"Токен для входа сохранён в {operator_path}", file=sys.stderr)
    shutil.rmtree(path / "factory")
    shutil.copytree(ROOT / "controlplane/templates/ai-factory/factory", path / "factory")
    shutil.copy2(ROOT / "controlplane/templates/ai-factory/runner.yaml", path / "runner.yaml")
    q = lambda x: json.dumps(x, ensure_ascii=False)
    (path / "config.yaml").write_text(f'''server:\n  listen: 127.0.0.1:7331\n  database: .m-factory/tickets.db\n  factory: factory\n  default_pipeline: ai-factory\n  default_repository: {q(repo)}\n  run_timeout: 60m\n\n{forge}:\n  url: {q(url)}\n  handle: {q(handle)}\n  repositories: [{q(repo)}]\n  single_account: {str(single).lower()}\n''')
    credentials = {"M_FACTORY_BOT_TOKEN": runner_token if forge == "gitea" else "", "M_FACTORY_MERGER_TOKEN": merger_token if forge == "gitea" else "", "GITHUB_BOT_TOKEN": runner_token if forge == "github" else "", "GITHUB_MERGER_TOKEN": merger_token if forge == "github" else ""}
    target = path / ".m-factory/gitea-credentials.env"
    fd = os.open(target, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w") as f:
        for key, value in credentials.items():
            f.write(f"{key}={shlex.quote(value)}\n")
    subprocess.run([str(ROOT / "bin/m-factory"), "factory", "validate", "--config", str(path / "config.yaml")], check=True, stdout=sys.stderr)
    save_pointer(path)
    return path


if __name__ == "__main__":
    try:
        print(setup())
    except (ValueError, OSError, subprocess.CalledProcessError) as exc:
        print(f"Настройка AI Factory: {exc}", file=sys.stderr)
        sys.exit(1)
