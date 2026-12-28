// The English dictionary, one file per area of the interface so that areas
// can be translated independently. A key may appear in several files only
// with the same translation (i18n.test.js checks).
import app from "./app.js";
import automations from "./automations.js";
import dashboard from "./dashboard.js";
import jobs from "./jobs.js";
import settings from "./settings.js";

export const parts = { app, automations, dashboard, jobs, settings };

export const en = Object.assign({}, ...Object.values(parts));
