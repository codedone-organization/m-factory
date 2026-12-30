#!/bin/sh
# Документация: после утверждённой разработки технический писатель приводит документацию
# репозитория в соответствие с requirements.md и acceptance-criteria.md. Шаг сам убирает
# всё, что агент изменил вне документации (factory_review.py scope documenter), и коммитит
# остальное отдельным коммитом. Если разработка не утверждена (попытки кончились и решает
# человек), документация не пишется: код ещё может измениться. Сбой агента роняет шаг.
set -e
D="$M_FACTORY_DIR"
if ! grep -q '"verdict": "accepted"' "$D/review.json" 2>/dev/null; then
  echo "docs: разработка не утверждена, документацию не обновляем"
  exit 0
fi
rm -f "$D/docs-summary.md"
before=$(git rev-parse HEAD)
env -u GITEA_TOKEN -u GITHUB_TOKEN m-runner agent documenter
# Коммиты делает шаг: оставляем работу агента, отменяем его коммиты.
[ "$(git rev-parse HEAD)" = "$before" ] || git reset --quiet --soft "$before"
factory_review.py clean
factory_review.py notes
factory_review.py scope documenter
git add -A -- . ':(exclude,glob)**/node_modules/**' ':(exclude,glob)**/.gradle/**' ':(exclude,glob)**/.venv/**' ':(exclude,glob)**/venv/**' ':(exclude,glob)**/*.feature'
if git diff --cached --quiet; then
  echo "docs: документацию менять не пришлось"
  exit 0
fi
git commit --quiet --no-verify -m "docs: обновить документацию по требованиям"
echo "docs: коммит $(git rev-parse --short HEAD)"
