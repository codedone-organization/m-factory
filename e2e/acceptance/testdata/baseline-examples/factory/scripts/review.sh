#!/bin/sh
# Ревью изменения. Сначала удаляется review.json от предыдущего шага, чтобы
# учитывался только вердикт этого ревью; если вердикта нет, шаг падает.
set -e
rm -f "$M_FACTORY_DIR/review.json"
m-factory agent review
m-factory verdict
