---
schedule: "0 3 * * 1-5"
timezone: UTC
repo: codedone-organization/m-factory
pipeline: rsi-observe
---
Выполните один ограниченный тик RSI (Recursive Self-Improvement) для `codedone-organization/m-factory` по `RSI.md` (режим 1: автоматизация M-Factory), `principles.md`, `VISION.md` и `SECURITY.md`.

1. Оставайтесь на выгруженной ветке (`$M_FACTORY_BRANCH`). Не создавайте и не переключайте ветки, не делайте push, не открывайте pull request и не делайте merge; следующие шаги пайплайна (`review`, `revise`, `publish`, `label-rsi`, `merge-gate`, `merge`) выполняют ревью, создание PR, установку лейбла `RSI` и проверки merge-gate в режиме наблюдения.
2. Перед правками убедитесь, что базовые проверки проходят: запустите `just check`, если `just` установлен, иначе запустите `python3 -m unittest discover -s scripts -p 'test_*.py'`, `python3 -m unittest discover -s deploy/kubernetes -p 'test_*.py'`, `python3 -m unittest discover -s deploy/cloudrun -p 'test_*.py'`, `(cd controlplane/web && npm ci && npm test && npm run build)`, `test -z "$(gofmt -l .)"`, `go vet ./...`, `go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...`, `go test -race ./...` и `go build ./...`.
3. Изучите последние pull request с лейблом `RSI` на хостинге задачи: в Gitea (`$M_FACTORY_FORGE` = `gitea`) — `curl -fsS -H "Authorization: token $GITEA_TOKEN" "$M_FACTORY_FORGE_URL/api/v1/repos/$M_FACTORY_REPOSITORY/pulls?state=all&labels=RSI&limit=10"`, на GitHub (`$M_FACTORY_FORGE` = `github`) — `curl -fsS -H "Authorization: Bearer $GITHUB_TOKEN" "https://api.github.com/search/issues?q=repo:$M_FACTORY_REPOSITORY+is:pr+label:RSI&sort=created&per_page=10"` (для GitHub Enterprise Server — `$M_FACTORY_FORGE_URL/api/v3/search/issues?...`). Затем выберите следующее недостаточно представленное направление из раздела 4 `principles.md`. Пропускайте изменения Web UI, которым нужен браузер, если раннер работает без браузера.
4. Выберите **одно** конкретное улучшение с высоким или средним эффектом, которое проходит все пять критериев Anti-Fluff Gate из раздела 3 `principles.md`. Если ни одно улучшение не проходит этот фильтр, оставьте ветку чистой, без коммитов, и запишите итог аудита в `$M_FACTORY_DIR/result.md`.
5. Если изменение касается производительности или покрытия тестами, измеряйте до правок; оставляйте правки производительности, только если замеры после них лучше.
6. Реализуйте минимальное чистое исправление и герметичные тесты, повторяйте проверки из пункта 2, пока они не станут зелёными, и аккуратно закоммитьте в `$M_FACTORY_BRANCH` с сообщением в формате Conventional Commits.
7. Никогда не ослабляйте тесты и проверки, не вносите несовместимых изменений схемы, CLI или API и никогда не развёртывайте в production.

Пишите `result.md` и другие тексты для людей на языке фабрики. Сообщения коммитов пишите по соглашениям репозитория.
