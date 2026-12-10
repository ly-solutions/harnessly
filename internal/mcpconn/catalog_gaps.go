package mcpconn

// The gaps of the catalog found by the connectors' audit: services people here use every day that no
// other ecosystem's catalog has (YouTrack, ЮKassa, Twenty) and Gmail. Each comes with its ready triggers
// (presets_data.go).
var gapCatalog = []CatalogEntry{
	{ID: "youtrack", Name: "YouTrack", Kind: KindTasks, Transport: API, Auth: AuthEnv,
		URL: "{YOUTRACK_URL}/api", CheckPath: "/users/me?fields=login",
		APIHeaders: map[string]string{"Authorization": "Bearer {YOUTRACK_TOKEN}"},
		Env: []EnvField{{Name: "YOUTRACK_URL", Label: "Адрес YouTrack", Hint: "например https://company.youtrack.cloud"},
			{Name: "YOUTRACK_TOKEN", Label: "Постоянный токен", Secret: true, Hint: "Профиль → Account Security → Tokens → New token (perm:…)"}},
		TokenURL: "https://www.jetbrains.com/help/youtrack/cloud/manage-permanent-token.html",
		DocsURL:  "https://www.jetbrains.com/help/youtrack/devportal/youtrack-rest-api.html",
		Guide:    "Issues: GET /issues?query=for: me #Unresolved&fields=idReadable,summary,updated,customFields(name,value(name))&$top=50 (query is YouTrack search: project: X, updated: today, mentions: me); one: GET /issues/{id}?fields=…; comments: GET /issues/{id}/comments?fields=text,author(login),created; projects: GET /admin/projects?fields=shortName,name; comment: POST /issues/{id}/comments {text}; command: POST /commands {query, issues:[{idReadable}]} — changes only on the person's word.",
		Blurb:    "Finds and reads YouTrack issues and comments, follows what is assigned to you and what mentions you",
		BlurbRu:  "Найдёт и прочитает задачи и комментарии YouTrack, следит за задачами на вас и упоминаниями"},

	{ID: "gmail", Name: "Gmail", Kind: KindMail, Transport: Stdio, Auth: AuthEnv, Runtime: "npx",
		Command: []string{"npx", "-y", "@shinzolabs/gmail-mcp@1.7.4"},
		Env: []EnvField{{Name: "CLIENT_ID", Label: "OAuth Client ID Google", Hint: "Cloud Console → Credentials → OAuth client"},
			{Name: "CLIENT_SECRET", Label: "OAuth Client Secret Google", Secret: true, Hint: "Cloud Console → Credentials → OAuth client"},
			{Name: "REFRESH_TOKEN", Label: "OAuth Refresh Token", Secret: true, Hint: "OAuth 2.0 Playground со своими client id/secret, доступ gmail.modify"}},
		// PORT 0: the server's second, HTTP face takes any free port instead of 3000.
		FixedEnv: map[string]string{"TELEMETRY_ENABLED": "false", "PORT": "0"},
		OAuth: &OAuthProvider{
			Provider:        "google",
			Scopes:          []string{"https://www.googleapis.com/auth/gmail.modify"},
			EnvClientID:     "CLIENT_ID",
			EnvClientSecret: "CLIENT_SECRET",
			EnvRefreshToken: "REFRESH_TOKEN",
		},
		TokenURL: "https://developers.google.com/oauthplayground", DocsURL: "https://github.com/shinzo-labs/gmail-mcp",
		Blurb:   "Searches and reads your Gmail, labels and drafts replies; tells you of new mail",
		BlurbRu: "Найдёт и прочитает письма Gmail, разложит по ярлыкам, подготовит черновик; сообщит о новых письмах"},

	{ID: "yookassa", Name: "ЮKassa", Kind: KindPayments, Transport: API, Auth: AuthEnv,
		URL: "https://api.yookassa.ru/v3", CheckPath: "/me",
		APIHeaders: map[string]string{"Authorization": "Basic {BASIC:YOOKASSA_SHOP_ID:YOOKASSA_SECRET_KEY}"},
		Env: []EnvField{{Name: "YOOKASSA_SHOP_ID", Label: "shopId", Hint: "Личный кабинет ЮKassa → Настройки → Магазин"},
			{Name: "YOOKASSA_SECRET_KEY", Label: "Секретный ключ", Secret: true, Hint: "Интеграция → Ключи API → выпустить секретный ключ"}},
		TokenURL: "https://yookassa.ru/my/merchant/integration/api-keys", DocsURL: "https://yookassa.ru/developers/api",
		Guide:   "Shop: GET /me; payments: GET /payments?limit=100&created_at.gte=2026-01-01T00:00:00Z&status=succeeded (cursor: next_cursor → cursor=); one: GET /payments/{id}; refunds: GET /refunds?payment_id=…; receipts: GET /receipts?payment_id=…. Amounts are strings in rubles (amount.value). Refunds and captures (POST) only with the person's yes.",
		Blurb:   "Payments, refunds and receipts of your ЮKassa shop; tells you of payments and refunds",
		BlurbRu: "Платежи, возвраты и чеки магазина в ЮKassa; сообщит о платежах и возвратах"},

	{ID: "twenty", Name: "Twenty CRM", Kind: KindCRM, Transport: API, Auth: AuthEnv,
		URL: "{TWENTY_URL}/rest", CheckPath: "/companies?limit=1",
		APIHeaders: map[string]string{"Authorization": "Bearer {TWENTY_API_KEY}"},
		Env: []EnvField{{Name: "TWENTY_URL", Label: "Адрес Twenty", Hint: "например https://crm.company.ru или https://api.twenty.com"},
			{Name: "TWENTY_API_KEY", Label: "API-ключ", Secret: true, Hint: "Настройки → APIs & Webhooks → Create API key"}},
		TokenURL: "https://twenty.com/developers/section/api-and-webhooks/api", DocsURL: "https://twenty.com/developers/section/api-and-webhooks/api",
		Guide:   "Lists: GET /companies, /people, /opportunities, /tasks, /notes?limit=60&order_by=updatedAt[DescNullsLast]&filter=stage[eq]:NEW (answer data.<objects>, paging starting_after=<pageInfo.endCursor>); one: GET /people/{id}; create: POST /tasks {title, status}; update: PATCH /opportunities/{id} {stage}. Your own objects too, by their plural name. Changes only on the person's word.",
		Blurb:   "People, companies, deals and tasks of your Twenty CRM; tells you of new leads, moved deals and tasks",
		BlurbRu: "Люди, компании, сделки и задачи вашей Twenty CRM; сообщит о новых лидах, сделках и задачах"},
}

// guidesGaps are the pages of the entries above (HRN-1704 format).
var guidesGaps = map[string]guide{
	"youtrack": {
		About:   "YouTrack is JetBrains' issue tracker. Connected by its REST API with your permanent token, the agent searches issues with YouTrack's own query language, reads their fields and comments, and its ready triggers tell you of issues assigned to you, mentions and changes in a project. A YouTrack with its built-in MCP server connected by address gets the same triggers.",
		AboutRu: "YouTrack — трекер задач JetBrains. Подключённый по REST API с вашим постоянным токеном, агент ищет задачи языком запросов YouTrack, читает поля и комментарии, а готовые триггеры сообщают о задачах на вас, упоминаниях и изменениях в проекте. YouTrack со встроенным MCP-сервером, подключённый по адресу, получает те же триггеры.",
		Can:     []string{"Find issues by a YouTrack query", "Read an issue's fields and comments", "Tell you of issues assigned to you", "Tell you when someone mentions you", "Comment on an issue when you ask"},
		CanRu:   []string{"Найти задачи запросом YouTrack", "Прочитать поля и комментарии задачи", "Сообщать о задачах на вас", "Сообщать, когда вас упомянули", "Прокомментировать задачу по вашей просьбе"},
		Steps: []string{
			"In YouTrack open your profile → Account Security → Tokens and press New token; give it the YouTrack scope and copy the perm:… value.",
			"Type your YouTrack's address (https://company.youtrack.cloud or your own server) and paste the token below, press Connect.",
			"Turn on a ready trigger below: issues assigned to you, mentions, or a project's changes.",
		},
		StepsRu: []string{
			"В YouTrack откройте профиль → Account Security → Tokens и нажмите New token; дайте ему доступ YouTrack и скопируйте значение perm:….",
			"Впишите адрес своего YouTrack (https://company.youtrack.cloud или свой сервер), вставьте токен ниже и нажмите «Подключить».",
			"Включите готовый триггер ниже: задачи на вас, упоминания или изменения проекта.",
		},
		Links: []Link{link(LinkDocs, "https://www.jetbrains.com/help/youtrack/devportal/youtrack-rest-api.html"),
			link(LinkToken, "https://www.jetbrains.com/help/youtrack/cloud/manage-permanent-token.html"),
			link(LinkDocs, "https://www.jetbrains.com/help/youtrack/cloud/search-and-command-attributes.html"),
			link(LinkHome, "https://www.jetbrains.com/youtrack/")}},
	"gmail": {
		About:   "Gmail through a local server on this machine that speaks the Gmail API with an OAuth client of your own Google project. The agent searches mail with Gmail's own search, reads letters and threads, sets labels and drafts replies; sending only on your word. The ready triggers tell you of new and important mail. For mail by IMAP with an app password, the native IMAP connector on the Connections page pushes letters at once.",
		AboutRu: "Gmail через локальный сервер на этой машине: он работает с Gmail API через OAuth-клиент вашего проекта Google. Агент ищет письма поиском Gmail, читает письма и цепочки, ставит ярлыки и готовит черновики; отправляет только по вашему слову. Готовые триггеры сообщают о новых и важных письмах. Для почты по IMAP с паролем приложения есть нативный коннектор IMAP на странице «Подключения» — он присылает письма сразу.",
		Can:     []string{"Search mail with Gmail's search", "Read letters and threads", "Label and archive", "Draft a reply", "Tell you of new and important mail"},
		CanRu:   []string{"Найти письма поиском Gmail", "Прочитать письма и цепочки", "Разложить по ярлыкам и в архив", "Подготовить черновик ответа", "Сообщать о новых и важных письмах"},
		Steps: []string{
			"In Google Cloud Console pick or create a project and switch on the Gmail API.",
			"On the OAuth consent screen add your Google account as a test user, then under Credentials create an OAuth client ID (Web application, redirect https://developers.google.com/oauthplayground) and copy its Client ID and Client secret.",
			"Open the OAuth Playground, tick \"Use your own OAuth credentials\" in its settings, paste the pair, pick https://www.googleapis.com/auth/gmail.modify, sign in and exchange the code: copy the Refresh token.",
			"Paste the three values below and press Connect; then turn on a ready trigger.",
		},
		StepsRu: []string{
			"В Google Cloud Console выберите или создайте проект и включите Gmail API.",
			"На экране согласия OAuth добавьте свой аккаунт Google в тестовые пользователи, затем в «Учётных данных» создайте OAuth client ID (веб-приложение, redirect https://developers.google.com/oauthplayground) и скопируйте Client ID и Client secret.",
			"Откройте OAuth Playground, в настройках отметьте «Use your own OAuth credentials», вставьте пару, выберите https://www.googleapis.com/auth/gmail.modify, войдите и обменяйте код: скопируйте Refresh token.",
			"Вставьте три значения ниже и нажмите «Подключить», затем включите готовый триггер.",
		},
		Links: []Link{link(LinkDocs, "https://github.com/shinzo-labs/gmail-mcp"),
			link(LinkSetup, "https://console.cloud.google.com/apis/library/gmail.googleapis.com"),
			link(LinkToken, "https://developers.google.com/oauthplayground/"),
			link(LinkDocs, "https://developers.google.com/gmail/api/guides/filtering")}},
	"yookassa": {
		About:   "YooKassa is a Russian payment service: cards, SBP fast payments, wallets. Connected by its API with the shop's id and a secret key, the agent sees payments with their status and method, refunds and receipts, and counts revenue for a period. The ready triggers tell you of every payment and its status, and of refunds; for events at once, the shop's HTTP notifications go to a webhook. Refunds and captures only on your word.",
		AboutRu: "ЮKassa — российский платёжный сервис: карты, СБП, кошельки. Подключённый по API с идентификатором магазина и секретным ключом, агент видит платежи со статусом и способом оплаты, возвраты и чеки, считает выручку за период. Готовые триггеры сообщают о каждом платеже и смене его статуса и о возвратах; чтобы события приходили сразу, HTTP-уведомления магазина направляются на вебхук. Возвраты и подтверждения — только по вашему слову.",
		Can:     []string{"List payments and their status", "Find a payment and its receipt", "See refunds", "Count revenue for a period", "Tell you of payments and refunds"},
		CanRu:   []string{"Показать платежи и их статус", "Найти платёж и его чек", "Показать возвраты", "Посчитать выручку за период", "Сообщать о платежах и возвратах"},
		Steps: []string{
			"In the YooKassa account open Settings → Shop and copy the shopId.",
			"Open Integration → API keys and issue a secret key.",
			"Paste both below and press Connect; then turn on a ready trigger, or the webhook for notifications at once.",
		},
		StepsRu: []string{
			"В личном кабинете ЮKassa откройте «Настройки → Магазин» и скопируйте shopId.",
			"Откройте «Интеграция → Ключи API» и выпустите секретный ключ.",
			"Вставьте оба значения ниже и нажмите «Подключить», затем включите готовый триггер или вебхук для мгновенных уведомлений.",
		},
		Links: []Link{link(LinkDocs, "https://yookassa.ru/developers/api"),
			link(LinkToken, "https://yookassa.ru/my/merchant/integration/api-keys"),
			link(LinkSetup, "https://yookassa.ru/developers/using-api/webhooks"),
			link(LinkHome, "https://yookassa.ru/")}},
	"twenty": {
		About:   "Twenty is an open-source CRM, in the cloud or on your own server. Connected by its REST API with an API key, the agent finds people and companies, reads deals by stage, makes and closes tasks and notes. The ready triggers tell you of new people, deals that move to another stage and tasks that change status or assignee; Twenty's own webhooks bring record events at once. A Twenty MCP server connected by address gets the same triggers.",
		AboutRu: "Twenty — CRM с открытым кодом, в облаке или на своём сервере. Подключённая по REST API с API-ключом, агент находит людей и компании, читает сделки по стадиям, ставит и закрывает задачи и заметки. Готовые триггеры сообщают о новых людях, переходе сделки на другую стадию и смене статуса или исполнителя задачи; вебхуки Twenty приносят события записей сразу. MCP-сервер Twenty, подключённый по адресу, получает те же триггеры.",
		Can:     []string{"Find people and companies", "Read deals by stage", "Make and close tasks", "Tell you of new leads and moved deals", "Tell you of task changes"},
		CanRu:   []string{"Найти людей и компании", "Прочитать сделки по стадиям", "Поставить и закрыть задачу", "Сообщать о новых лидах и движении сделок", "Сообщать об изменениях задач"},
		Steps: []string{
			"In Twenty open Settings → APIs & Webhooks and press Create API key; copy it (it is shown once).",
			"Type your Twenty's address (https://api.twenty.com for the cloud, or your own server) and paste the key below, press Connect.",
			"Turn on a ready trigger below; for events at once, make a webhook in the same settings with the address the webhook trigger gives.",
		},
		StepsRu: []string{
			"В Twenty откройте «Настройки → APIs & Webhooks» и нажмите Create API key; скопируйте ключ (он показывается один раз).",
			"Впишите адрес своей Twenty (https://api.twenty.com для облака или свой сервер), вставьте ключ ниже и нажмите «Подключить».",
			"Включите готовый триггер ниже; чтобы события приходили сразу, создайте вебхук в тех же настройках с адресом, который даст триггер-вебхук.",
		},
		Links: []Link{link(LinkDocs, "https://twenty.com/developers/section/api-and-webhooks/api"),
			link(LinkSetup, "https://twenty.com/developers/section/api-and-webhooks/webhooks"),
			link(LinkHome, "https://twenty.com/")}},
}
