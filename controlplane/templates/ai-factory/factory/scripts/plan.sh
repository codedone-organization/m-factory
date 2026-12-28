#!/bin/sh
# Архитектор выбирает библиотеки и готовит скиллы. Подключает их разработчик.
# Сценарии прячутся в хранилище до разработки: ни архитектор, ни разработчик их не видят,
# а в план они не должны попасть. bdd-paths.json архитектора называет каталоги реализации BDD:
# разработчику их менять нельзя.
set -e
D="$M_FACTORY_DIR"
factory_review.py bdd-resume
rm -f "$D/implementation-plan.md" "$D/dependencies.json" "$D/bdd-paths.json" "$D/conflicts.md"
before=$(git rev-parse HEAD)
env -u GITEA_TOKEN -u GITHUB_TOKEN m-runner agent architect-plan
[ "$(git rev-parse HEAD)" = "$before" ] || git reset --quiet --soft "$before"
if [ -s "$D/conflicts.md" ]; then
  { echo "Архитектор нашёл противоречивые требования; решить должен человек:"; echo; cat "$D/conflicts.md"; } > "$D/result.md"
  cat "$D/result.md" >&2
  exit 1
fi
[ -s "$D/implementation-plan.md" ] || { echo "plan: архитектор не записал implementation-plan.md" >&2; exit 1; }
factory_review.py plan-check
factory_review.py bdd-paths
factory_review.py plan-skills
