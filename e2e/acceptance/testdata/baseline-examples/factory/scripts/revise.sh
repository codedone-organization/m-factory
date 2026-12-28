#!/bin/sh
# Исправляет найденное на ревью, затем проводит ревью заново. Агент, который
# вносил исправления, их не оценивает: учитывается вердикт свежего ревью.
# Если ревью ничего не потребовало, агент не запускается.
set -e
[ "$(m-factory verdict)" = revision_needed ] || exit 0
m-factory agent revise
mv "$M_FACTORY_DIR/review.json" "$M_FACTORY_DIR/first-review.json"
m-factory agent review
m-factory verdict
