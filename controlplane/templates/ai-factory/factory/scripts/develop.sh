#!/bin/sh
# Цикл разработки AI Factory. В каждой попытке разработчик пишет production-код и
# модульные тесты (и сам их запускает) по требованиям, критериям приёмки и плану
# архитектора; BDD-сценариев он не видит. Затем QA пишет реализацию BDD-сценариев,
# запускает все BDD-тесты и выносит вердикт; шаг сам запускает все тесты (модульные и BDD),
# а независимый ревьюер оценивает тот же коммит. Каждая роль меняет только свою зону.
# Любой запрос изменений начинает следующую попытку с их замечаний в feedback.md,
# написанных на языке требований: фильтр не пропускает в них сценарии.
# Все утвердили: review.json получает accepted. Попытки кончились: review.json просит
# решения человека, и pull request остаётся открытым. Сбой агента роняет шаг; сбой
# никогда не считается утверждением.
#
# Сценарии лежат в хранилище вне рабочей копии и вне control-каталога. В рабочей копии и
# в control-каталоге они есть только в фазе QA (bdd-expose ... до конца попытки), а
# перед фазой разработчика убираются (bdd-hide). Ни в один коммит попытки они не попадают:
# их коммитит одним отдельным коммитом bdd-publish после приёмки или после последней попытки.
set -e
D="$M_FACTORY_DIR"
# Локальная настройка root имеет приоритет над переменными задачи.
if [ -f /etc/m-factory/developer-user ]; then
  M_FACTORY_DEVELOPER_USER=$(cat /etc/m-factory/developer-user)
  [ -n "$M_FACTORY_DEVELOPER_USER" ] || { echo "developer: пустой /etc/m-factory/developer-user" >&2; exit 1; }
  export M_FACTORY_DEVELOPER_USER
fi
max="${M_FACTORY_INPUT_MAX_ATTEMPTS:-3}"
developer_active=0
checkpoint_on_failure() {
  status=$?
  trap - EXIT
  if [ "$status" -ne 0 ]; then
    if [ "$developer_active" -eq 1 ]; then
      factory_review.py developer-cleanup || echo "develop: не удалось удалить копию разработчика" >&2
      factory_review.py bdd-restore developer || echo "develop: не удалось восстановить BDD" >&2
    fi
    factory_review.py bdd-checkpoint || echo "develop: не удалось сохранить BDD для повтора" >&2
  fi
  exit "$status"
}
trap checkpoint_on_failure EXIT
rm -f "$D/feedback.md" "$D/iterations.md" "$D/review.json"
attempt=1
while [ "$attempt" -le "$max" ]; do
  echo "== попытка $attempt из $max"
  rm -f "$D/guard.json" "$D/qa.json" "$D/independent-review.json" "$D/test-command.sh" "$D/test-results.txt"
  # Фаза разработчика: в рабочей копии нет *.feature этой задачи, в control-каталоге нет файлов
  # со сценариями. Видны requirements.md, acceptance-criteria.md, implementation-plan.md и feedback.md.
  factory_review.py bdd-hide
  # При ошибке агента восстановить файлы HEAD, удалённые на время его фазы.
  developer_active=1
  developer_copy=$(factory_review.py developer-copy)
  developer_control=$(factory_review.py developer-control)
  if [ -n "${M_FACTORY_DEVELOPER_USER:-}" ]; then
    developer_status=0
    (
      cd "$developer_copy"
      set -- /usr/bin/env -i HOME="/home/$M_FACTORY_DEVELOPER_USER" USER="$M_FACTORY_DEVELOPER_USER" \
        LOGNAME="$M_FACTORY_DEVELOPER_USER" \
        PATH="/home/$M_FACTORY_DEVELOPER_USER/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin" \
        M_FACTORY_DIR="$developer_control" M_FACTORY_LANGUAGE="${M_FACTORY_LANGUAGE:-}" \
        M_FACTORY_REPO="${M_FACTORY_REPO:-}" M_FACTORY_BRANCH="${M_FACTORY_BRANCH:-}" \
        M_FACTORY_BASE_BRANCH="${M_FACTORY_BASE_BRANCH:-}" M_FACTORY_BASE_REF="${M_FACTORY_BASE_REF:-}" \
        M_FACTORY_HARNESS="${M_FACTORY_HARNESS:-}" M_FACTORY_MODEL="${M_FACTORY_MODEL:-}" LANG="${LANG:-C.UTF-8}"
      [ "${HTTPS_PROXY+x}" != x ] || set -- "$@" "HTTPS_PROXY=$HTTPS_PROXY"
      [ "${HTTP_PROXY+x}" != x ] || set -- "$@" "HTTP_PROXY=$HTTP_PROXY"
      [ "${ALL_PROXY+x}" != x ] || set -- "$@" "ALL_PROXY=$ALL_PROXY"
      [ "${NO_PROXY+x}" != x ] || set -- "$@" "NO_PROXY=$NO_PROXY"
      [ "${https_proxy+x}" != x ] || set -- "$@" "https_proxy=$https_proxy"
      [ "${http_proxy+x}" != x ] || set -- "$@" "http_proxy=$http_proxy"
      [ "${all_proxy+x}" != x ] || set -- "$@" "all_proxy=$all_proxy"
      [ "${no_proxy+x}" != x ] || set -- "$@" "no_proxy=$no_proxy"
      [ "${SSL_CERT_FILE+x}" != x ] || set -- "$@" "SSL_CERT_FILE=$SSL_CERT_FILE"
      [ "${SSL_CERT_DIR+x}" != x ] || set -- "$@" "SSL_CERT_DIR=$SSL_CERT_DIR"
      [ "${NODE_EXTRA_CA_CERTS+x}" != x ] || set -- "$@" "NODE_EXTRA_CA_CERTS=$NODE_EXTRA_CA_CERTS"
      [ "${REQUESTS_CA_BUNDLE+x}" != x ] || set -- "$@" "REQUESTS_CA_BUNDLE=$REQUESTS_CA_BUNDLE"
      # Учётные данные harness из env раннера: refresh-токен входа, скопированного из профиля
      # раннера, разработчик потерял бы при первом обновлении входа раннером.
      [ "${CLAUDE_CODE_OAUTH_TOKEN+x}" != x ] || set -- "$@" "CLAUDE_CODE_OAUTH_TOKEN=$CLAUDE_CODE_OAUTH_TOKEN"
      [ "${ANTHROPIC_API_KEY+x}" != x ] || set -- "$@" "ANTHROPIC_API_KEY=$ANTHROPIC_API_KEY"
      [ "${OPENAI_API_KEY+x}" != x ] || set -- "$@" "OPENAI_API_KEY=$OPENAI_API_KEY"
      [ "${GEMINI_API_KEY+x}" != x ] || set -- "$@" "GEMINI_API_KEY=$GEMINI_API_KEY"
      sudo -n -u "$M_FACTORY_DEVELOPER_USER" -- "$@" /usr/local/bin/m-runner agent developer
    ) || developer_status=$?
    # Новые файлы принадлежат разработчику: дайте раннеру возможность их прочитать
    # и удалить копию даже после ошибки агента.
    # find запускает -exec из исходного каталога. Рабочая копия раннера
    # разработчику недоступна, поэтому исходным каталогом должна быть копия.
    (cd "$developer_copy" && sudo -n -u "$M_FACTORY_DEVELOPER_USER" -- /usr/bin/env /usr/bin/find . \
      -user "$M_FACTORY_DEVELOPER_USER" -type d -exec /usr/bin/chmod u+rwx '{}' \;)
    (cd "$developer_copy" && sudo -n -u "$M_FACTORY_DEVELOPER_USER" -- /usr/bin/env /usr/bin/find . \
      -user "$M_FACTORY_DEVELOPER_USER" ! -type l -exec /usr/bin/setfacl -m "u:$(id -un):rwX,m::rwX" '{}' +)
    [ "$developer_status" -eq 0 ] || exit "$developer_status"
  else
    (cd "$developer_copy" && env -u GITEA_TOKEN -u GITHUB_TOKEN M_FACTORY_DIR="$developer_control" m-runner agent developer)
  fi
  factory_review.py developer-apply
  factory_review.py developer-cleanup
  factory_review.py clean
  factory_review.py notes
  factory_review.py bdd-restore developer
  developer_active=0
  factory_review.py scope developer
  git add -A -- . ':(exclude,glob)**/node_modules/**' ':(exclude,glob)**/.gradle/**' ':(exclude,glob)**/.venv/**' ':(exclude,glob)**/.venv-*/**' ':(exclude,glob)**/venv/**' ':(exclude,glob)**/venv-*/**' ':(exclude,glob)**/*.feature'
  if ! git diff --cached --quiet; then
    git commit --quiet --no-verify -m "feat: попытка $attempt"
    echo "- попытка $attempt: коммит разработчика $(git rev-parse --short HEAD)" >> "$D/iterations.md"
  elif [ ! -e "$D/feedback.md" ] && ! git diff --quiet "${M_FACTORY_BASE_REF:-origin/HEAD}...HEAD" -- . ':(exclude,glob)**/*.feature'; then
    # Повторный запуск задачи: работа прежних прогонов уже в ветке, а замечаний к ней в этом
    # прогоне ещё нет. Её проверяют QA, тесты и ревью, а не отклоняют за отсутствие правок.
    echo "- попытка $attempt: разработчик ничего не изменил, проверяется работа, уже лежащая в ветке" >> "$D/iterations.md"
  else
    echo "- попытка $attempt: разработчик ничего не изменил" >> "$D/iterations.md"
    printf '# Замечания\n\n- **DEV-1** [BLOCKER, блокирующее]: Вы ничего не изменили. Реализуйте план.\n' > "$D/feedback.md"
    attempt=$((attempt + 1))
    continue
  fi
  # Фаза QA: сценарии выложены в рабочую копию (без коммита) и в control-каталог.
  # QA пишет реализацию BDD-сценариев, запускает все BDD-тесты и пишет qa.json.
  factory_review.py bdd-expose
  before=$(git rev-parse HEAD)
  env -u GITEA_TOKEN -u GITHUB_TOKEN m-runner agent qa
  [ "$(git rev-parse HEAD)" = "$before" ] || git reset --quiet --soft "$before"
  factory_review.py clean
  factory_review.py notes
  factory_review.py bdd-restore qa
  factory_review.py scope qa
  git add -A -- . ':(exclude,glob)**/node_modules/**' ':(exclude,glob)**/.gradle/**' ':(exclude,glob)**/.venv/**' ':(exclude,glob)**/.venv-*/**' ':(exclude,glob)**/venv/**' ':(exclude,glob)**/venv-*/**' ':(exclude,glob)**/*.feature'
  if ! git diff --cached --quiet; then
    git commit --quiet --no-verify -m "test(bdd): реализация сценариев, попытка $attempt"
    echo "- попытка $attempt: коммит QA $(git rev-parse --short HEAD)" >> "$D/iterations.md"
  fi
  # Решают тесты, а не модель: шаг сам запускает все тесты, модульные и BDD. Без токенов хостинга.
  set +e
  # Команду запуска определяет QA по проекту и записывает в control-каталог.
  if [ -s "$D/test-command.sh" ]; then
    env -u GITEA_TOKEN -u GITHUB_TOKEN sh "$D/test-command.sh" > "$D/test-results.txt" 2>&1
  else
    echo "QA не записал test-command.sh" > "$D/test-results.txt"
    false
  fi
  tests_exit=$?
  set -e
  echo "тесты завершились с кодом $tests_exit"
  factory_review.py guard
  if factory_review.py judge qa "$tests_exit"; then
    env -u GITEA_TOKEN -u GITHUB_TOKEN m-runner agent independent-review
    if factory_review.py judge independent-review 0; then
      factory_review.py bdd-check
      factory_review.py bdd-publish
      factory_review.py accept
      echo "утверждено с попытки $attempt"
      exit 0
    fi
  fi
  # Замечания идут разработчику на языке требований: тексты сценариев и пути к *.feature вычищаются.
  factory_review.py feedback-filter
  attempt=$((attempt + 1))
done
# Попытки кончились: человеку нужна ветка, в которой реализация BDD не висит без сценариев.
factory_review.py bdd-publish
factory_review.py exhausted "$max"
echo "нет утверждения после попыток: $max; pull request будет ждать человека"
