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
max="${M_FACTORY_INPUT_MAX_ATTEMPTS:-3}"
rm -f "$D/feedback.md" "$D/iterations.md" "$D/review.json"
attempt=1
while [ "$attempt" -le "$max" ]; do
  echo "== попытка $attempt из $max"
  rm -f "$D/guard.json" "$D/qa.json" "$D/independent-review.json" "$D/test-command.sh" "$D/test-results.txt"
  # Фаза разработчика: в рабочей копии нет *.feature этой задачи, в control-каталоге нет файлов
  # со сценариями. Видны requirements.md, acceptance-criteria.md, implementation-plan.md и feedback.md.
  factory_review.py bdd-hide
  before=$(git rev-parse HEAD)
  env -u GITEA_TOKEN -u GITHUB_TOKEN m-runner agent developer
  # Коммиты делает шаг: оставляем работу агента, отменяем его коммиты.
  [ "$(git rev-parse HEAD)" = "$before" ] || git reset --quiet --soft "$before"
  factory_review.py clean
  factory_review.py bdd-restore developer
  factory_review.py scope developer
  git add -A -- . ':(exclude,glob)**/node_modules/**' ':(exclude,glob)**/.gradle/**' ':(exclude,glob)**/.venv/**' ':(exclude,glob)**/venv/**' ':(exclude,glob)**/*.feature'
  if git diff --cached --quiet; then
    echo "- попытка $attempt: разработчик ничего не изменил" >> "$D/iterations.md"
    printf '# Замечания\n\n- **DEV-1** [BLOCKER, блокирующее]: Вы ничего не изменили. Реализуйте план.\n' > "$D/feedback.md"
    attempt=$((attempt + 1))
    continue
  fi
  git commit --quiet --no-verify -m "feat: попытка $attempt"
  echo "- попытка $attempt: коммит разработчика $(git rev-parse --short HEAD)" >> "$D/iterations.md"
  # Фаза QA: сценарии выложены в рабочую копию (без коммита) и в control-каталог.
  # QA пишет реализацию BDD-сценариев, запускает все BDD-тесты и пишет qa.json.
  factory_review.py bdd-expose
  before=$(git rev-parse HEAD)
  env -u GITEA_TOKEN -u GITHUB_TOKEN m-runner agent qa
  [ "$(git rev-parse HEAD)" = "$before" ] || git reset --quiet --soft "$before"
  factory_review.py clean
  factory_review.py bdd-restore qa
  factory_review.py scope qa
  git add -A -- . ':(exclude,glob)**/node_modules/**' ':(exclude,glob)**/.gradle/**' ':(exclude,glob)**/.venv/**' ':(exclude,glob)**/venv/**' ':(exclude,glob)**/*.feature'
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
