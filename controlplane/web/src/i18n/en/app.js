// English for the interface texts of app. Keys are the Russian source texts
// exactly as passed to t(), tx() or countOf(); plural forms are keyed
// "one|few|many" and map to [singular, plural].
export default {
  // main.jsx: shell and navigation
  "админ": "admin",
  "участник": "member",
  "наблюдатель": "viewer",
  "Автомат.": "Autom.",
  "Настройки": "Settings",
  "Загрузка M-Factory": "Loading M-Factory",
  "Загрузка страницы": "Loading page",
  "Основная навигация": "Main navigation",
  "Настройки требуют внимания": "Settings need attention",
  "Включить тёмную тему": "Switch to dark theme",
  "Включить светлую тему": "Switch to light theme",
  "Тёмная тема": "Dark theme",
  "Светлая тема": "Light theme",
  "Выход": "Signing out",
  "Выйти": "Sign out",

  // settings-page.jsx
  "Настройка требует внимания": "Setup needs attention",

  // interface-settings.jsx
  "Язык интерфейса в этом браузере и язык текстов фабрики.": "The interface language in this browser and the language of the factory's texts.",
  "Язык интерфейса": "Interface language",
  "Язык": "Language",
  "Как на сервере ({language})": "Same as the server ({language})",
  "Выбор хранится в этом браузере. По умолчанию — {setting} в config.yaml. Страница перезагрузится.": "Your choice is kept in this browser. The default is {setting} in config.yaml. The page will reload.",
  "Язык текстов фабрики": "Factory text language",
  "Загрузка": "Loading",
  "На этом языке агенты пишут требования, планы, BDD-сценарии, отчёты, замечания ревью и описания pull request. Задаётся полем {field} в factory.yaml.": "The language agents write requirements, plans, BDD scenarios, reports, review comments and pull request descriptions in. Set by the {field} field in factory.yaml.",

  // api.js and ai.js
  "Войдите, чтобы продолжить.": "Sign in to continue.",
  "Запрос не выполнен ({status})": "Request failed ({status})",
  "Применено: {changes}.": "Applied: {changes}.",
  "Конфигурация перечитана, изменений нет.": "Configuration reloaded, no changes.",
  "Нужен перезапуск control plane: {settings}.": "Control plane restart needed: {settings}.",

  // components/ui
  "Повтор": "Retrying",
  "Повторить": "Retry",
  "Не удалось загрузить страницу. Возможно, M-Factory обновился в фоне.": "Could not load the page. M-Factory may have been updated in the background.",

  // sign-in.jsx
  "Ваша учётная запись отключена. Чтобы вернуть доступ, обратитесь к администратору.": "Your account is disabled. Ask an administrator to restore access.",
  "Ваша учётная запись Gitea не приглашена в этот экземпляр M-Factory. Попросите у администратора ссылку-приглашение.": "Your Gitea account has not been invited to this M-Factory instance. Ask an administrator for an invite link.",
  "Вход через Gitea отменён.": "Gitea sign-in was cancelled.",
  "Не удалось завершить вход через Gitea. Попробуйте ещё раз.": "Could not finish signing in with Gitea. Try again.",
  "Ссылка-приглашение недействительна или устарела.": "The invite link is invalid or has expired.",
  "Этот токен недействителен. Проверьте его или создайте новый командой m-factory token create <name>.": "This token is not valid. Check it or create a new one with m-factory token create <name>.",
  "Проверка ссылки-приглашения…": "Checking the invite link…",
  "Вас пригласили с ролью {role}. Чтобы принять приглашение, продолжите через Gitea.": "You have been invited as {role}. Continue with Gitea to accept the invite.",
  "Продолжить через Gitea": "Continue with Gitea",
  "или войдите по токену": "or sign in with a token",
  "Токен создаётся командой {command}.": "Create a token with {command}.",
  "Вход": "Signing in",
  "Войти": "Sign in",

  // ai-page.jsx
  "Какие пайплайны и агенты сейчас настроены?": "Which pipelines and agents are set up now?",
  "Добавь автоматизацию, которая раз в неделю обновляет зависимости": "Add an automation that updates dependencies once a week",
  "Объясни, как устроен пайплайн по умолчанию": "Explain how the default pipeline works",
  "Действия агента": "Agent actions",
  "Думает…": "Thinking…",
  "Агент {harness}, модель {model}. Меняет конфигурацию фабрики, репозитории только читает{count}.": "Agent {harness}, model {model}. Changes the factory's configuration and only reads repositories{count}.",
  "Агент {harness}. Меняет конфигурацию фабрики, репозитории только читает{count}.": "Agent {harness}. Changes the factory's configuration and only reads repositories{count}.",
  "Применить конфигурацию": "Apply configuration",
  "Новый чат": "New chat",
  "{problem}. Установите программу или выберите другой harness в разделе {section} файла {file} и выполните {command}.": "{problem}. Install it or choose another harness in the {section} section of {file}, then run {command}.",
  "Чат с AI": "AI chat",
  "Спросите о фабрике или попросите её изменить": "Ask about the factory or ask to change it",
  "Агент работает в папке с конфигурацией и может править {config}, {runner} и {factory}. Подключённые репозитории ({icon} ветка по умолчанию) он только читает.": "The agent works in the configuration folder and can edit {config}, {runner} and {factory}. It only reads connected repositories ({icon} default branch).",
  "Сообщение для AI": "Message to AI",
  "Напишите сообщение. Enter отправляет, Shift+Enter переносит строку.": "Write a message. Enter sends, Shift+Enter starts a new line.",
  "Остановить ответ": "Stop the answer",
  "Стоп": "Stop",
  "Отправить": "Send",
  "Браузер не сохраняет настройки этого сайта, например в приватном режиме. Язык остался прежним.": "This browser does not keep settings for this site, for example in private mode. The language did not change.",
};
