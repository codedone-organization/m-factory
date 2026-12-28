#!/bin/sh
# Клонирует репозиторий задачи с его хостинга (Gitea или GitHub) в рабочую копию
# и переключается на ветку задачи. Задача, запущенная снова после потери раннера,
# продолжает с того, что успела запушить. Credential helper раннера отвечает
# только для этого репозитория. Раннеры старых версий задают только
# M_FACTORY_GITEA_*.
set -e
forge_url="${M_FACTORY_FORGE_URL:-${M_FACTORY_GITEA_URL:-}}"
repository="${M_FACTORY_REPOSITORY:-${M_FACTORY_GITEA_REPOSITORY:-}}"
: "${forge_url:?checkout: M_FACTORY_FORGE_URL не задан; в control plane нужен gitea.url или github.url}"
: "${repository:?checkout: M_FACTORY_REPOSITORY не задан}"
delay="${M_FACTORY_CLONE_RETRY_DELAY:-2}"
attempt=1
while true; do
  status=0
  git clone --quiet "$forge_url/$repository.git" . || status=$?
  if [ "$status" -eq 0 ]; then
    break
  fi
  if [ "$attempt" -ge 3 ]; then
    exit "$status"
  fi
  echo "checkout: клонирование не удалось (попытка $attempt из 3); повтор через ${delay} с" >&2
  sleep "$delay"
  find . -maxdepth 1 ! -name . -exec rm -rf -- {} +
  attempt=$((attempt + 1))
  delay=$((delay * 2))
done
if [ -n "${M_FACTORY_BASE_BRANCH:-}" ]; then
  if ! git fetch --quiet origin "+refs/heads/$M_FACTORY_BASE_BRANCH:refs/remotes/origin/$M_FACTORY_BASE_BRANCH"; then
    echo "checkout: целевой базовой ветки '$M_FACTORY_BASE_BRANCH' нет в origin" >&2
    exit 1
  fi
fi
if git switch "$M_FACTORY_BRANCH" 2> /dev/null; then
  exit 0
fi
if [ -n "${M_FACTORY_BASE_BRANCH:-}" ]; then
  git switch --no-track -c "$M_FACTORY_BRANCH" "origin/$M_FACTORY_BASE_BRANCH"
else
  git switch -c "$M_FACTORY_BRANCH"
fi
