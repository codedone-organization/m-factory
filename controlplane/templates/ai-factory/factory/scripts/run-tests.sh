#!/bin/sh
# Запускает тесты репозитория для пайплайна ai-factory. Решает код
# выхода, поэтому скрипт никогда не превращает падение в успех.
#
# 1. Приоритет у команды из .m-factory/test-command в БАЗОВОЙ ветке. Она читается из
#    базы, а не из рабочей копии, поэтому агент-разработчик не может изменить способ проверки.
# 2. Иначе тип проекта определяется по рабочей копии на каждой попытке (пустой
#    репозиторий получает файлы проекта с первой попытки разработчика):
#      Python (pyproject.toml, setup.py, requirements*.txt, *.py)  pytest в venv
#      Node (package.json со скриптом test)                       npm test
#      Go (go.mod)                                                go test ./...
#      Maven (pom.xml)                                            mvn test
#      Gradle (gradlew)                                           ./gradlew test
#      Rust (Cargo.toml)                                          cargo test
#    Если в репозитории несколько типов, запускаются все, и все должны пройти. Makefile
#    с целью `test` заменяет их: это собственный способ тестирования репозитория.
# 3. Если ничего не найдено, скрипт падает: изменение без тестов не готово.
#
# Зависимости Python ставятся в venv в $M_FACTORY_DIR, вне коммита.
set -u
base="${M_FACTORY_BASE_REF:-origin/HEAD}"

if pinned=$(git show "$base:.m-factory/test-command" 2>/dev/null) && [ -n "$(printf %s "$pinned" | tr -d '[:space:]')" ]; then
  echo "run-tests: .m-factory/test-command из $base: $pinned"
  exec sh -c "$pinned"
fi

has_py=false
if [ -f pyproject.toml ] || [ -f setup.py ] || ls requirements*.txt >/dev/null 2>&1 || \
   [ -n "$(git ls-files '*.py' 2>/dev/null | head -1)" ] || [ -n "$(find . -name '*.py' -not -path './.git/*' -print -quit)" ]; then
  has_py=true
fi

if $has_py; then
  V="${M_FACTORY_DIR:-.}/venv"
  [ -x "$V/bin/python" ] || python3 -m venv "$V" || exit 1
  echo "run-tests: зависимости Python в $V"
  "$V/bin/pip" install -q --disable-pip-version-check pytest || exit 1
  for r in requirements*.txt; do
    [ -f "$r" ] && { "$V/bin/pip" install -q --disable-pip-version-check -r "$r" || exit 1; }
  done
  if [ -f pyproject.toml ] || [ -f setup.py ]; then
    # Несуществующие extras дают только предупреждение; проект, который не ставится, падает.
    "$V/bin/pip" install -q --disable-pip-version-check -e ".[test,dev]" || exit 1
  fi
  PATH="$V/bin:$PATH"; export PATH VIRTUAL_ENV="$V"
fi

if [ -f Makefile ] && grep -qE '^test:' Makefile; then
  echo "run-tests: make test"
  exec make test
fi

ran=false
fail=0
run() {
  ran=true
  echo "run-tests: $*"
  sh -c "$*" || fail=1
}

$has_py && run python -m pytest -q
if [ -f package.json ]; then
  test_script=$(node -p 'require("./package.json").scripts?.test || ""') || exit 1
  if [ -n "$test_script" ]; then
    if [ -f package-lock.json ]; then
      run "npm ci --no-audit --no-fund && npm test"
    else
      run "npm install --no-audit --no-fund && npm test"
    fi
  fi
fi
[ -f go.mod ] && run go test ./...
[ -f pom.xml ] && run mvn -q -B test
[ -x gradlew ] && run ./gradlew test
[ -f Cargo.toml ] && run cargo test

if ! $ran; then
  echo "run-tests: тесты не найдены. Добавьте тесты (или Makefile с целью test) либо задайте .m-factory/test-command." >&2
  exit 1
fi
exit $fail
