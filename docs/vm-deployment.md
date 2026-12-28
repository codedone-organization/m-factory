# Запуск M-Factory на VM

На VM можно разместить control plane (управляющий сервер) и раннер или только раннер.
Используйте отдельную непривилегированную учётную запись на доверенной Linux-VM. Ничто на VM
не должно быть доступно из интернета: control plane слушает на `127.0.0.1`, к интерфейсу вы
подключаетесь через SSH, а M-Factory опрашивает Gitea, а не принимает вебхуки.

<a id="set-up-with-the-script"></a>
## Установка скриптом

Скрипт собирает M-Factory из исходников того клона репозитория, в котором он лежит, поэтому
сначала установите Go и клонируйте репозиторий. Затем от root, на Ubuntu или Debian:

```sh
apt-get install -y ca-certificates curl git
git clone https://github.com/codedone-organization/m-factory.git /usr/local/src/m-factory
cd /usr/local/src/m-factory
bash scripts/setup-vm.sh
```

Скрипт собирает и устанавливает `/usr/local/bin/m-factory`, ставит Git, Claude Code и Codex,
выполняет `m-factory init` от имени пользователя `m-factory` в `/home/m-factory` и устанавливает
сервисы systemd из `deploy/systemd`, которые запускаются из этого каталога. В конце он выводит
оставшиеся шаги. Чтобы хранить конфигурацию в git, перед запуском скрипта сделайте
`/home/m-factory` клоном своего репозитория; `init` сохраняет уже существующие файлы.

<a id="configure-it"></a>
## Настройка

От имени пользователя `m-factory` (`su - m-factory`), в `/home/m-factory`:

1.  В `config.yaml` задайте `gitea.url`, `gitea.handle` (аккаунт раннера) и перечислите в
    `gitea.repositories` репозитории, с которыми могут работать задачи.
2.  Настройте два аккаунта Gitea и защитите каждую ветку по умолчанию, как описано в разделе
    [Gitea](gitea.md), а токены поместите в env-файлы, описанные ниже.
3.  Выберите, как агент будет входить в систему. Чтобы использовать вход в Claude, задайте
    `env: []` и `login: true` в `runner.yaml`, затем один раз запустите `claude` от имени
    пользователя `m-factory` и войдите. Чтобы вместо этого использовать API-ключ, оставьте
    `env: [ANTHROPIC_API_KEY]` и поместите ключ в `/etc/m-factory/runner.env`. См.
    [Учётные данные](credentials.md).

Затем от root запустите раннер и проверьте оба сервиса:

```sh
systemctl restart m-factory-control-plane
systemctl enable --now m-factory-runner
systemctl status m-factory-control-plane m-factory-runner
```

Последующие правки `config.yaml` (репозитории, автоматизации, issue в Gitea,
`gitea.auto_merge`, `gitea.steward_retries`) или файлов в `factory/` можно применить на
лету, без перезапуска control plane и без прерывания выполняющихся задач:

```sh
su - m-factory -c 'cd && m-factory reload'
```

Изменения `server.listen`, `server.public_url`, `server.trusted_proxy_hops`,
`server.database`, `server.tls_cert`, `server.tls_key`, `auth.*`, `notify.webhook`, `gitea.url`, `gitea.ca_file` или
`/etc/m-factory/*.env` по-прежнему требуют перезапуска сервиса (`m-factory reload` называет
каждую настройку, которой он нужен).

<a id="credentials"></a>
## Учётные данные

Секреты хранятся в двух файлах, которые может читать только root. systemd передаёт их
сервисам. В каждом лежит токен своего аккаунта Gitea.

| Файл | Содержит |
| --- | --- |
| `/etc/m-factory/control-plane.env` | `GITEA_TOKEN` аккаунта для merge (он также читает [issue в Gitea](gitea-issues.md) и комментирует их) и, для репозиториев на [GitHub](github.md), `GITHUB_TOKEN` аккаунта merger. |
| `/etc/m-factory/runner.env` | `GITEA_TOKEN` и/или `GITHUB_TOKEN` аккаунта раннера и переменные, перечисленные в `env` в `runner.yaml`, например `ANTHROPIC_API_KEY` |

См. [Учётные данные](credentials.md).

<a id="reach-the-ui"></a>
## Доступ к интерфейсу

Оставьте control plane на `127.0.0.1` и пробросьте его порт через SSH. На своём компьютере
выполните эту команду и не закрывайте её:

```sh
ssh -N -L 7331:127.0.0.1:7331 USER@VM_HOST
```

`-N` не выполняет на VM никакой команды, а `-L` перенаправляет `127.0.0.1:7331` на вашем
компьютере на тот же адрес на VM. Чтобы сократить команду, добавьте VM в `~/.ssh/config`:

```text
Host m-factory
  HostName VM_HOST
  User root
  LocalForward 7331 127.0.0.1:7331
```

После этого туннель открывает `ssh -N m-factory`.

Создайте себе токен на VM. Он выводится один раз, поэтому скопируйте его:

```sh
su - m-factory -c 'm-factory token create your-name'
```

Откройте `http://127.0.0.1:7331` и войдите с этим токеном.

<a id="check-it-works"></a>
## Проверка работы

- Страница **Раннеры** показывает раннер и его свободные слоты.
- `systemctl status m-factory-control-plane m-factory-runner` показывает оба сервиса как активные.
- `journalctl -u m-factory-runner -f` показывает работу раннера в реальном времени, а
  `journalctl -u m-factory-control-plane -f` — работу control plane.

Для первой настоящей задачи выберите **Новая задача**, укажите репозиторий и дайте небольшой
промпт, например добавить раздел в README. Страница задачи показывает каждый шаг по мере
выполнения, а задача завершается pull request, который мержится, как только проходят его
проверки, если включён `gitea.auto_merge`. Если задача падает с ошибкой, страница показывает,
какой шаг упал и почему.

<a id="a-runner-on-another-machine"></a>
## Раннер на другой машине

На control plane задайте в `listen` частный адрес и создайте токен для раннера. На другой
машине задайте `control_plane` и `token_file` в `runner.yaml`. См. [Раннеры](runners.md).
Раннер сам подключается к серверу, поэтому входящий маршрут к нему не нужен.

<a id="upgrade"></a>
## Обновление

От root сохраните старый бинарный файл, обновите клон и соберите новый бинарный файл:

```sh
cp -p /usr/local/bin/m-factory /usr/local/bin/m-factory.previous
cp -p /usr/local/bin/m-runner /usr/local/bin/m-runner.previous
cd /usr/local/src/m-factory && git pull --ff-only
go build -trimpath -o bin/m-factory ./controlplane
go build -trimpath -o bin/m-runner ./runner
install -o root -g root -m 0755 bin/m-factory /usr/local/bin/m-factory
install -o root -g root -m 0755 bin/m-runner /usr/local/bin/m-runner
```

Когда ни одна задача не выполняется, остановите control plane и сделайте резервную копию базы данных
(см. [Миграции и откат](#migrations)): новая версия может изменить схему при первом запуске.

```sh
systemctl stop m-factory-control-plane
su - m-factory -c 'sqlite3 .m-factory/tickets.db ".backup .m-factory/tickets.db.pre-upgrade"'
```

Затем перезапустите оба сервиса и проверьте, что control plane готов
(`/readyz` отвечает 200, когда процесс работает и база данных отвечает) и что запущена новая версия:

```sh
systemctl restart m-factory-control-plane m-factory-runner
curl -fsS http://127.0.0.1:7331/readyz
m-factory version
```

`/healthz` называет версию, только если `server.public_url` не задан или указывает на loopback; на
публичном развёртывании он отвечает `{"ok":true}`, поэтому версию сверяйте по `m-factory version`.

Затем проверьте токен раннера. Токен, созданный до появления ролей у токенов, показывает роль
`any`. Он по-прежнему принимает прогоны, но также может входить в веб-приложение и
использовать API. Выведите список токенов:

```sh
su - m-factory -c 'm-factory token list'
```

Если токен раннера показывает `any`, выдайте раннеру токен с ролью runner. Запишите его в файл
токена раннера, перезапустите раннер, затем отзовите старый токен по имени. Здесь это
`local`:

```sh
su - m-factory -c 'umask 077; m-factory token create local-runner --runner > .m-factory/runner.token'
systemctl restart m-factory-runner
su - m-factory -c 'm-factory token revoke local'
```

Чтобы откатиться, остановите сервисы, верните резервную копию базы данных, сделанную перед
обновлением, установите предыдущий бинарный файл и запустите сервисы:

```sh
systemctl stop m-factory-control-plane m-factory-runner
su - m-factory -c 'cp -p .m-factory/tickets.db.pre-upgrade .m-factory/tickets.db && rm -f .m-factory/tickets.db-wal .m-factory/tickets.db-shm'
install -o root -g root -m 0755 /usr/local/bin/m-factory.previous /usr/local/bin/m-factory
install -o root -g root -m 0755 /usr/local/bin/m-runner.previous /usr/local/bin/m-runner
systemctl start m-factory-control-plane m-factory-runner
```

Задачи, созданные после обновления, при этом пропадут: их ветки и pull request остаются в Gitea.

<a id="upgrading-from-the-previous-release"></a>
## Обновление с предыдущего выпуска

Этот выпуск — первый под именем M-Factory. Прежние имена каталога состояния, переменных окружения,
сервисов и меток не поддерживаются, поэтому обновление с предыдущего выпуска делается вручную, по
шагам ниже. Сначала сделайте резервную копию базы данных (см. [Миграции и откат](#migrations)).

1. **Остановите все экземпляры предыдущего выпуска** — control plane и все раннеры, включая
   раннеры на других машинах, — и не запускайте их снова. Базовая миграция при первом запуске
   перестраивает уникальные индексы. На PostgreSQL она ждёт блокировку не дольше 5 секунд
   (`lock_timeout`): если в это время работает экземпляр прежнего выпуска, миграция откатывается,
   и control plane не запускается. Тогда остановите оставшиеся экземпляры и перезапустите control
   plane — миграция повторится целиком.
2. **Перенесите каталог состояния и переименуйте переменные окружения.** Переименуйте прежний
   каталог состояния в `.m-factory/` (вместе с базой SQLite, токеном раннера и рабочим каталогом
   раннера). Все переменные окружения теперь начинаются с `M_FACTORY_`: каталог состояния задаёт
   `M_FACTORY_DIR`, адрес и токен для CLI — `M_FACTORY_URL` и `M_FACTORY_TOKEN` и так далее.
   Переименуйте переменные с прежним префиксом в окружении сервисов, в файлах окружения и в
   секретах. Переменные без префикса (`GITEA_TOKEN`, `GITHUB_TOKEN`, `DATABASE_URL`) не меняются.
   Сервисы systemd теперь называются `m-factory-control-plane` и `m-factory-runner`: установите
   их из `deploy/systemd/`, а прежние отключите и удалите.
3. **Обновите файлы фабрики.** Шаги пайплайнов вызывают исполняемый файл `m-runner` (`m-runner agent`,
   `m-runner push` и т. д.) и читают переменные `M_FACTORY_*`, поэтому шаги, созданные прежним выпуском, без обновления не работают.
   Выполните `m-factory factory upgrade`. Файлы, которые вы меняли, команда не перезаписывает, а
   показывает их diff: перенесите в них новое имя исполняемого файла и переменных вручную или
   выполните `m-factory factory upgrade --force`, если ваши правки не нужны.
4. **Сохраните лейбл Gitea Issues.** Лейбл-триггер по умолчанию теперь `m-factory`. Если вы
   пользовались лейблом по умолчанию, до первого запуска явно задайте в `config.yaml` прежний
   лейбл в `gitea_issues.label`. Иначе при первом опросе задачи из issue, на которых стоит только
   прежний лейбл, отменяются: control plane считает, что лейбл с issue сняли.
5. **Ветки задач.** Новые задачи работают в ветках `m-factory/<job-id>`. Pull request, открытые
   прежним выпуском, M-Factory по-прежнему отслеживает по записанному номеру pull request: их merge
   и закрытие видны, а ответ или перезапуск задачи обновляют тот же pull request в его ветке.
6. **Удалите контейнеры и ресурсы прежнего раннера.** Раннеры Docker и Kubernetes находят свои
   контейнеры и Job по меткам, а прежний раннер ставил метки со своим именем. Новый раннер их не
   видит и не удаляет. Найдите и удалите их вручную, подставив метку прежнего раннера (её видно в
   `docker inspect` или `kubectl describe` любого его контейнера или Job):

   ```sh
   # Docker: метка managed-by прежнего раннера
   docker ps -a --filter "label=<прежняя-метка-managed-by>" --format '{{.ID}} {{.Names}} {{.Status}}'
   docker ps -aq --filter "label=<прежняя-метка-managed-by>" | xargs -r docker rm -f
   # Kubernetes: Job, которые создал прежний раннер, в namespace раннера
   kubectl get jobs -n <namespace> -l "app.kubernetes.io/managed-by=<прежнее-значение>"
   kubectl delete jobs -n <namespace> -l "app.kubernetes.io/managed-by=<прежнее-значение>"
   ```

   Ресурсы, которые создали прежние манифесты из `deploy/kubernetes/` (namespace, Deployment,
   Secret и прочие с прежним именем), тоже удалите вручную после того, как примените новые.
7. **Соберите образы сами.** Образы контейнеров M-Factory не публикуются: адреса вида
   `ghcr.io/codedone-organization/m-factory…` в примерах — только образцы имени. Соберите образы из
   этого репозитория (`deploy/docker/control-plane.Dockerfile`, `deploy/docker/runner.Dockerfile`,
   `deploy/kubernetes/runner.Dockerfile`, `deploy/kubernetes/control-plane.Dockerfile`,
   `deploy/cloudrun/Dockerfile`), запушьте в свой реестр и укажите их в `runner.yaml` и в манифестах. См. [Раннеры](runners.md#docker-runner).

После этого запустите сервисы и проверьте работу, как в разделе [Обновление](#upgrade).

<a id="migrations"></a>
## Миграции и откат

Схема базы данных версионируется одинаково для SQLite и PostgreSQL. Каждая версия схемы — одна
миграция в `controlplane/tickets/migrations.go`; control plane применяет недостающие при запуске,
каждую в своей транзакции, и записывает номер версии в таблицу `schema_migrations`. Миграция,
которая не удалась, ничего не меняет, и control plane не запускается, пока причина не устранена.
Несколько control plane на одной базе PostgreSQL применяют миграции по очереди под advisory lock.

Перед обновлением делайте резервную копию базы данных (для SQLite нужна утилита `sqlite3`, пакет
`sqlite3` в Debian и Ubuntu):

```sh
# SQLite, согласованная копия даже на работающей базе
sqlite3 .m-factory/tickets.db ".backup .m-factory/tickets.db.pre-upgrade"
# PostgreSQL
pg_dump --format=custom --file=m-factory-pre-upgrade.dump "$DATABASE_URL"
```

Миграции работают только вперёд: откат — это восстановление резервной копии и запуск
предыдущего бинарного файла (для PostgreSQL — `pg_restore --clean --if-exists --dbname="$DATABASE_URL"
m-factory-pre-upgrade.dump`). Бинарный файл, которому схема базы новее известной ему, не
запускается и пишет `database schema version N is newer than this m-factory build (max M); upgrade
the binary or restore the pre-upgrade backup`. Версии до первого выпуска M-Factory эту проверку не
делают, поэтому перед их запуском обязательно восстановите копию.

База данных от прежних выпусков (SQLite без записанных версий или PostgreSQL с версиями 1–19)
обновляется при первом запуске до той же схемы, что у новой базы: недостающие таблицы, столбцы и
индексы добавляются, а оставшиеся от старых версий строки исправляются (лишние задачи одного
расписания в `working` отменяются, прогоны ревьюеров в очереди отменяются, задачи в `needs_you`
переходят в `failed`).

<a id="back-up"></a>
## Резервное копирование

Делайте резервную копию `.m-factory/tickets.db` согласованным способом копирования SQLite, а
также каталога фабрики. Gitea хранит ветки и pull request, но не историю задач и не журнал
учёта (ledger). Используйте один control plane на одну базу данных.
