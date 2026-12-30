#!/bin/sh
# Перед публикацией подтягивает базовую ветку, если она ушла вперёд, пока шла задача
# (например, смержили другой pull request в те же файлы). Без этого pull request
# открылся бы с конфликтом. Конфликт разрешает агент resolve, сохраняя смысл обеих
# сторон; шаг проверяет, что маркеров конфликта не осталось, коммитит merge и заново
# запускает тесты QA (test-command.sh), если они есть. Падающие тесты роняют шаг.
# С этого шага PR Steward продолжает задачу, когда открытый pull request получил конфликт.
set -e
D="$M_FACTORY_DIR"
base_ref="${M_FACTORY_BASE_REF:-origin/HEAD}"
if [ -n "${M_FACTORY_BASE_BRANCH:-}" ]; then
  git fetch --quiet origin "+refs/heads/$M_FACTORY_BASE_BRANCH:refs/remotes/origin/$M_FACTORY_BASE_BRANCH"
else
  git fetch --quiet origin
  git remote set-head origin --auto > /dev/null 2>&1 || true
fi
if git merge-base --is-ancestor "$base_ref" HEAD; then
  echo "sync: ветка уже содержит $base_ref"
  exit 0
fi
if git merge --quiet --no-edit --no-ff "$base_ref" > /dev/null 2>&1; then
  echo "sync: $base_ref смержен без конфликтов"
else
  conflicted=$(git diff --name-only --diff-filter=U)
  [ -n "$conflicted" ] || { echo "sync: merge $base_ref не удался" >&2; exit 1; }
  echo "sync: конфликты с $base_ref: $(echo "$conflicted" | tr '\n' ' ')"
  printf '%s\n' "$conflicted" > "$D/merge-conflicts.txt"
  env -u GITEA_TOKEN -u GITHUB_TOKEN m-runner agent resolve
  # Коммиты делает шаг: агент мог закоммитить сам или остановить merge.
  git rev-parse -q --verify MERGE_HEAD > /dev/null || { echo "sync: merge прерван, конфликт не разрешён" >&2; exit 1; }
  factory_review.py clean
  factory_review.py notes
  git add -A -- . ':(exclude,glob)**/node_modules/**' ':(exclude,glob)**/.gradle/**' ':(exclude,glob)**/.venv/**' ':(exclude,glob)**/.venv-*/**' ':(exclude,glob)**/venv/**' ':(exclude,glob)**/venv-*/**'
  left=$(git diff --cached --check "$base_ref" 2>/dev/null | grep 'leftover conflict marker' || true)
  if [ -n "$left" ]; then
    echo "sync: остались маркеры конфликта:" >&2
    echo "$left" >&2
    exit 1
  fi
  git commit --quiet --no-verify --no-edit
  echo "sync: конфликты разрешены, коммит $(git rev-parse --short HEAD)"
fi
if [ -s "$D/test-command.sh" ]; then
  if ! env -u GITEA_TOKEN -u GITHUB_TOKEN sh "$D/test-command.sh" > "$D/test-results.txt" 2>&1; then
    tail -40 "$D/test-results.txt" >&2
    echo "sync: после merge $base_ref тесты падают" >&2
    exit 1
  fi
  echo "sync: тесты после merge прошли"
fi
