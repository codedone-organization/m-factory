#!/bin/sh
# Пушит ветку, затем agents/publish.md открывает pull request. Если хостинг
# отклоняет push, шаг падает с ответом хостинга, задача завершается ошибкой,
# и шаг merge не запускается. Ветке без новых коммитов относительно базовой
# ветки изменения не понадобились, поэтому ничего не пушится.
set -e
base_ref="${M_FACTORY_BASE_REF:-origin/HEAD}"
ahead=$(git rev-list --count "$base_ref..HEAD")
if [ "$ahead" = 0 ]; then
  [ -s "$M_FACTORY_DIR/result.md" ] || echo "Изменения не понадобились." > "$M_FACTORY_DIR/result.md"
  exit 0
fi
m-factory push
m-factory agent publish
