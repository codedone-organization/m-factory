import React, { useEffect, useState } from "react";
import { Select } from "@/components/ui/select";
import { api, SignedOutError } from "./api.js";
import { language, languageName, languages, personalLanguage, savePersonalLanguage, serverLanguage, t, tx } from "./i18n.js";
import { SettingsHead } from "./setup-page.jsx";

// reloadPage applies a new language: every label is built when the app loads.
function reloadPage() {
  globalThis.location?.reload();
}

// InterfacePage lets a person pick the interface's language for this browser,
// over server.language, and shows the language the factory's agents write in.
export function InterfacePage({ onSignedOut, onReload = reloadPage }) {
  const [factoryLanguage, setFactoryLanguage] = useState("");
  const [factoryError, setFactoryError] = useState("");
  const [personal, setPersonal] = useState(personalLanguage);
  const [saveError, setSaveError] = useState("");

  useEffect(() => {
    let live = true;
    api("/api/v1/factory")
      .then(view => { if (live) setFactoryLanguage(view?.language || "ru"); })
      .catch(failure => {
        if (!live) return;
        if (failure instanceof SignedOutError) onSignedOut?.();
        else setFactoryError(failure.message);
      });
    return () => { live = false; };
  }, [onSignedOut]);

  function choose(code) {
    if (!savePersonalLanguage(code)) {
      setSaveError(t("Браузер не сохраняет настройки этого сайта, например в приватном режиме. Язык остался прежним."));
      return;
    }
    setSaveError("");
    setPersonal(code);
    if ((code || serverLanguage()) !== language()) onReload();
  }

  return <>
    <SettingsHead title={t("Интерфейс")} sub={t("Язык интерфейса в этом браузере и язык текстов фабрики.")} />

    <section className="panel settings-language" aria-labelledby="interface-language-heading">
      <h2 id="interface-language-heading" className="label">{t("Язык интерфейса")}</h2>
      <label className="field-label" htmlFor="interface-language">{t("Язык")}</label>
      <Select id="interface-language" value={personal} onChange={choose}>
        <option value="">{t("Как на сервере ({language})", { language: languageName(serverLanguage()) })}</option>
        {languages.map(item => <option key={item.code} value={item.code} lang={item.code}>{item.name}</option>)}
      </Select>
      {saveError && <p className="form-error" role="alert">{saveError}</p>}
      <p className="field-hint">{tx("Выбор хранится в этом браузере. По умолчанию — {setting} в config.yaml. Страница перезагрузится.", { setting: <code>server.language</code> })}</p>
    </section>

    <section className="panel settings-language" aria-labelledby="factory-language-heading">
      <h2 id="factory-language-heading" className="label">{t("Язык текстов фабрики")}</h2>
      {factoryError
        ? <p className="form-error" role="alert">{factoryError}</p>
        : <p className="settings-language-value" aria-busy={!factoryLanguage || undefined}>{factoryLanguage ? languageName(factoryLanguage) : t("Загрузка")}</p>}
      <p className="field-hint">{tx("На этом языке агенты пишут требования, планы, BDD-сценарии, отчёты, замечания ревью и описания pull request. Задаётся полем {field} в factory.yaml.", { field: <code>language</code> })}</p>
    </section>
  </>;
}
