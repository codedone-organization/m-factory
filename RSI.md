# Регламент рекурсивного самоулучшения (RSI) M-Factory

Используйте этот регламент, чтобы выполнять ограниченную автономную работу по улучшению `codedone-organization/m-factory` — либо как **плановую автоматизацию M-Factory с одним PR** (рекомендуется для постоянного сопровождения), либо как **ограниченный спринт с целью из нескольких PR**.

Каждое изменение RSI должно соответствовать [WORKFLOW.md](WORKFLOW.md), [principles.md](principles.md), [VISION.md](VISION.md) и [SECURITY.md](SECURITY.md).

<a id="mode-1-scheduled-1-pr-m-factory-automation-recommended"></a>
## Режим 1: плановая автоматизация M-Factory с одним PR (рекомендуется)

Используйте этот режим для ночных или будничных прогонов по расписанию внутри M-Factory:

1. Добавьте [controlplane/templates/pipelines/rsi-observe.yaml](controlplane/templates/pipelines/rsi-observe.yaml) как `rsi-observe:` в `pipelines:` файла `factory/factory.yaml` (или скопируйте его в `factory/pipelines/rsi-observe.yaml`, если пайплайны хранятся по каталогам) и скопируйте [controlplane/templates/automations/rsi-nightly.md](controlplane/templates/automations/rsi-nightly.md) в `factory/automations/rsi-nightly.md`, затем выполните `m-factory reload`.
2. В этом пайплайне `checkout` готовит `$M_FACTORY_BRANCH` (`m-factory/<job-id>`), `implement` остаётся на `$M_FACTORY_BRANCH` и локально коммитит **одно** улучшение (или не делает ни одного коммита и записывает итог аудита в `$M_FACTORY_DIR/result.md`, если ни одно улучшение не проходит Anti-Fluff Gate), `review` и `revise` выполняют новый проход ревью только на чтение, `publish` пушит и открывает PR, `label-rsi` ставит лейбл `RSI`, `merge-gate` оценивает риск локально без токенов GitHub, а `merge` запускается с `M_FACTORY_AUTO_MERGE=false`, поэтому каждый ночной PR ждёт ревью человеком.
3. Чередуйте семь направлений из раздела 4 [principles.md](principles.md):
   1. Корректность и надёжность (Correctness & Reliability)
   2. Безопасность и границы доверия (Security & Trust Boundaries)
   3. Скорость и эффективность ресурсов (Speed & Resource Efficiency)
   4. UX и качество исполнения (UX & Craft) (Web UI + CLI + API/MCP)
   5. Онбординг, развёртывание и документация (Onboarding, Deployments & Documentation)
   6. Глубина покрытия тестами (Test Coverage Depth)
   7. Структурная простота (Structural Simplicity)
4. На минимальных headless-раннерах, где не установлены `just` или браузер, запускайте команды проверки из `Justfile` напрямую и пропускайте изменения Web UI, требующие браузера.

<a id="mode-2-bounded-multi-pr-goal-sprint-interactive-or-agent-cli"></a>
## Режим 2: ограниченный спринт с целью из нескольких PR (интерактивно или через CLI агента)

Вставьте этот промпт в интерактивную автономную сессию с целью, когда проводите отдельный рывок улучшений вне пайплайна M-Factory:

```text
Improve codedone-organization/m-factory across the seven pillars in principles.md Section 4:
Correctness & Reliability, Security & Trust Boundaries, Speed & Resource Efficiency,
UX & Craft, Onboarding/Deployments/Docs, Test Coverage Depth, and Structural Simplicity.

Authority:
- Branch from origin/main as rsi/<short-kebab-slug>, push branches, and open PRs labeled RSI.
- Merge policy: [LEAVE PRS OPEN FOR HUMAN REVIEW | SQUASH-MERGE ONLY WHEN ALL REQUIRED CI CHECKS, BRANCH PROTECTION, AND AN INDEPENDENT PR REVIEW PASS WITH ALL THREADS RESOLVED].
- Never push directly to main, never force-push main, never bypass branch protection, never run destructive database migrations, and never deploy to production unless a separate deployment and rollback runbook is explicitly authorized.

Hard rails:
- Follow WORKFLOW.md, principles.md, VISION.md, and SECURITY.md on every PR.
- Never weaken tests, staticcheck, go vet, -race, timeouts, sandboxes, or CI gates.
- Preserve all public CLI flags, HTTP/MCP endpoints, config schemas, and SQLite/PostgreSQL compatibility. Log breaking improvements for human review instead of shipping them.
- Circuit breakers: at most 2 fix attempts per PR; stop after [10] PRs are opened (whether merged or left open for review), when no remaining item clears principles.md Section 3 (Stop Rule), or immediately after 2 consecutive failed or abandoned PRs.

Setup before PR 1:
1. Confirm `just check` passes on `origin/main`.
2. Ensure the `RSI` GitHub label exists (`gh label create RSI --color 0E8A16 --description "Recursive self-improvement" 2>/dev/null || true`).
3. Capture baseline coverage, web test count, bundle size, and key benchmarks.
4. Build a prioritized backlog rotating across all seven pillars.

Per-iteration loop:
1. Sync with `origin/main` and cut `rsi/<short-kebab-slug>`.
2. Measure before changing on performance or coverage work; keep performance edits only when after-benchmarks improve.
3. Implement the minimal fix with hermetic tests, then run `just check` plus `go test -race -count=5 <touched-pkg>`.
4. Commit locally, run a fresh read-only diff review per WORKFLOW.md Step 4, fix all confirmed P1 and P2 issues, and re-run `just check`.
5. Open a PR labeled `RSI` following `.github/PULL_REQUEST_TEMPLATE.md` and watch CI and review threads until green.

Final report:
- Every PR with merge commit SHA (or PR URL), pillar, summary, and before/after receipts.
- Ordered per-PR revert commands (`git revert <merge-sha>`, newest first) rather than a commit range.
- Deferred breaking or architectural items for Linear ENG tickets.
```

<a id="safety-and-circuit-breakers"></a>
## Безопасность и предохранители

- **Право на merge отделено от права на деплой:** никогда не запускайте деплой в продакшен из промпта RSI, если это явно не разрешено при наличии чистых резервных копий, проверки отсутствия активных задач, проверки работоспособности и автоматического отката. Режим 1 по умолчанию использует `rsi-observe` (`M_FACTORY_AUTO_MERGE=false`).
- **Пауза оператором при повторных сбоях:** сейчас M-Factory не приостанавливает автоматически расписания, которые падают. Если 2 плановых прогона RSI подряд завершились ошибкой или закрылись без merge, отключите или приостановите автоматизацию, пока человек не проверит исходное состояние.
- **Никаких PR ради галочки:** выпустить ноль PR за тик всегда лучше, чем выпустить косметический diff.
