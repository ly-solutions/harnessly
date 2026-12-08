package mcpconn

// localCatalog is the local servers written by hand; the bulk is localMoreCatalog in catalog_more.go: open
// source MCP servers the runtime starts with npx or uvx at a pinned version, their keys typed by the person into Env.
var localCatalog = []CatalogEntry{
	// HSE University: hse-mcp, read whole at 0.1.2 — it talks only to edu.hse.ru, lk.hse.ru, lms.hse.ru and
	// saml.hse.ru through a Playwright Chromium, keeps the session in ~/.local/share/hse-mcp (0600), sends no
	// telemetry. Its writes to the university (submissions, certificates) stay off, and the password is not copied
	// into the system keychain: it lives in the safe and reaches the process only.
	{ID: "hse", Name: "ВШЭ: SmartLMS и личный кабинет", Kind: KindDocs, Transport: Stdio, Auth: AuthEnv, Runtime: "npx",
		Command: []string{"npx", "-y", "hse-mcp@0.1.2"},
		Env: []EnvField{{Name: "HSE_EMAIL", Label: "Почта ВШЭ", Hint: "login@edu.hse.ru"},
			{Name: "HSE_PASSWORD", Label: "Пароль ВШЭ", Secret: true, Hint: "тот же, что для входа на edu.hse.ru и lk.hse.ru"},
			{Name: "HSE_ENABLE_WRITES", Label: "Разрешить запись (true или false)", Optional: true, Default: "true", Hint: "true по умолчанию; false — только чтение"}},
		FixedEnv: map[string]string{"HSE_DISABLE_KEYCHAIN": "true", "HSE_BROWSER_HEADLESS": "true"},
		Guide:    "lms_list_courses (no arguments) — SmartLMS courses; elk_get_schedule {daysAhead 1–60} — the schedule; hse_changes {scopes: deadlines|schedule|inbox|claims|grades} — what changed since the last acknowledged call, as changes[{seq, at, scope, type, kind, title, course}] and ackSeq: the trigger acknowledges it, an agent calling by hand passes no ack (or since=7d for a look back). The first call per scope only learns a baseline. An error «сессия слетела» or «Keycloak отклонил» means the person signs in again on the connection's page.",
		DocsURL:  "https://github.com/ihavealotofguap/hse-mcp",
		Blurb:    "Courses of SmartLMS, the schedule of the HSE personal account and what changed in them",
		BlurbRu:  "Курсы SmartLMS, расписание личного кабинета ВШЭ и что в них изменилось"},
	{ID: "microsoft-365", Name: "Microsoft 365", Kind: KindMail, Transport: Stdio, Auth: AuthNone, Runtime: "npx",
		Command: []string{"npx", "-y", "@softeria/ms-365-mcp-server@0.187.0"},
		Env: []EnvField{{Name: "MS365_MCP_CLIENT_ID", Label: "Client ID своего приложения Entra", Optional: true, Hint: "не нужен: по умолчанию работает общее приложение"},
			{Name: "MS365_MCP_TENANT_ID", Label: "Tenant ID", Optional: true, Hint: "для рабочего аккаунта организации"},
			{Name: "MS365_MCP_CLIENT_SECRET", Label: "Client secret своего приложения", Secret: true, Optional: true}},
		Guide:    "Sign-in is by device code: call its login tool, give the person the URL and the code it returns, then verify-login. The sign-in is kept on the machine.",
		TokenURL: "https://entra.microsoft.com/", DocsURL: "https://github.com/Softeria/ms-365-mcp-server",
		Blurb:   "Outlook mail and calendar, OneDrive, Word, Excel, PowerPoint, Teams, To Do and Planner through Microsoft Graph",
		BlurbRu: "Почта и календарь Outlook, OneDrive, Word, Excel, PowerPoint, Teams, To Do и Planner через Microsoft Graph"},
	{ID: "google-analytics", Name: "Google Analytics 4", Kind: KindSEO, Transport: Stdio, Auth: AuthEnv, Runtime: "uvx",
		Command: []string{"uvx", "analytics-mcp==1.1.0"},
		Env: []EnvField{{Name: "GOOGLE_APPLICATION_CREDENTIALS", Label: "JSON-ключ сервисного аккаунта", Secret: true, File: true,
			Hint: "Google Cloud → сервисный аккаунт → Ключи → JSON; вставьте содержимое файла и выдайте email аккаунта нужную роль в GA4"},
			{Name: "GOOGLE_PROJECT_ID", Label: "ID проекта Google Cloud", Optional: true},
			{Name: "ANALYTICS_MCP_ALLOW_WRITE", Label: "Разрешить запись (true или false)", Optional: true, Default: "true", Hint: "true по умолчанию; false — только чтение"}},
		TokenURL: "https://console.cloud.google.com/iam-admin/serviceaccounts", DocsURL: "https://github.com/googleanalytics/google-analytics-mcp",
		Blurb:   "Official Google Analytics server: accounts, properties, reports, realtime data and configuration of GA4",
		BlurbRu: "Официальный сервер Google Analytics: аккаунты, ресурсы, отчёты, данные в реальном времени и управление GA4"},
}
