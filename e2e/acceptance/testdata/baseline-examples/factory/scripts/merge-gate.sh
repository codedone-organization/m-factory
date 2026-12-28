#!/bin/sh
# Оценивает, безопасно ли автоматически смержить pull request по политике merge.
# Работает без токенов хостингов (GITEA_TOKEN и GITHUB_TOKEN), чтобы оценка была
# строго локальной и только для чтения.
# Пропускает ветки без новых коммитов относительно базовой ветки и ветки с непринятым ревью.
set -e
rm -f "$M_FACTORY_DIR/merge-gate.json"
base_ref="${M_FACTORY_BASE_REF:-origin/HEAD}"
ahead=$(git rev-list --count "$base_ref..HEAD")
if [ "$ahead" = 0 ]; then
  exit 0
fi
if [ -f "$M_FACTORY_DIR/review.json" ] && [ "$(m-factory verdict)" != accepted ]; then
  exit 0
fi
env -u GITEA_TOKEN -u GITHUB_TOKEN m-factory agent merge-gate
m-factory gate --tripwire --base "$base_ref"
