#!/bin/sh
# Бизнес-аналитик, затем BDD-сценарии (первые два этапа AI Factory). Меняться могут
# только *.feature-файлы. Шаг не коммитит их: он забирает сценарии из рабочей копии в
# $M_FACTORY_DIR/bdd/ (разработчик их не увидит), блокирует контрольной суммой и пишет
# bdd-review.md для gate утверждения.
set -e
D="$M_FACTORY_DIR"
factory_review.py spec-start
# Доработка после gate: прежние сценарии возвращаются в рабочую копию, чтобы BDD-агент их исправил.
factory_review.py bdd-draft
rm -f "$D/requirements.md" "$D/acceptance-criteria.md" "$D/questions.md" "$D/questions.json" "$D/bdd-summary.md" "$D/bdd-review.md" "$D/guard.json"
env -u GITEA_TOKEN -u GITHUB_TOKEN m-runner agent business-analyst
for f in requirements.md acceptance-criteria.md; do
  [ -s "$D/$f" ] || { echo "spec: аналитик не записал $f" >&2; exit 1; }
done
rm -f "$D/bdd-layout.json"
env -u GITEA_TOKEN -u GITHUB_TOKEN m-runner agent architect-bdd
factory_review.py bdd-layout
env -u GITEA_TOKEN -u GITHUB_TOKEN m-runner agent bdd
factory_review.py spec-check
factory_review.py bdd-layout-check
factory_review.py bdd-pack
factory_review.py bdd-lock
factory_review.py review-md
