package mcpconn

// The ready triggers of the catalog. Each recipe is written against the service's documented answer and,
// where a key was at hand, run once by hand; presets_test.go runs every recipe on a fixture of that answer. Where the
// service posts its own events (GitHub, GitLab, Twenty, ЮKassa) a webhook preset comes beside the poll.
//
// Keys of catalogPresets are catalog ids; a key with "@" is not an entry: its presets go to a server found by its
// signature tools (a plugin's YouTrack or Twenty MCP server).

import "encoding/json"

// R is a recipe written as Go data.
type R map[string]any

func rcp(r R) json.RawMessage {
	b, err := json.Marshal(r)
	if err != nil {
		panic(err)
	}
	return b
}

func param(name, label, labelRu, hint, hintRu string) PresetParam {
	return PresetParam{Name: name, Label: label, LabelRu: labelRu, Hint: hint, HintRu: hintRu}
}

func optional(p PresetParam) PresetParam { p.Optional = true; return p }

func withDefault(p PresetParam, v string) PresetParam { p.Default = v; return p }

// Gateways of the services whose MCP server is one tool in front of many.
var twentyGateway = R{"list": "get_tool_catalog", "call": "execute_tool", "nameArg": "toolName", "argsArg": "arguments",
	"listArgs": json.RawMessage(`{"categories":["DATABASE_CRUD"]}`), "learn": "learn_tools"}

// gitWebhook is a webhook preset of GitHub or GitLab: it registers itself in the repository with a token typed on the
// page, else the page shows the address to paste.
func gitWebhook(id, preset, name, nameRu, about, aboutRu, placeholder string, kinds []string) TriggerPreset {
	return TriggerPreset{ID: id, Name: name, NameRu: nameRu, About: about, AboutRu: aboutRu,
		Webhook: &WebhookPreset{Preset: preset, Kinds: kinds,
			Values: map[string]string{"target": "{{param:target}}", "serviceURL": "{{param:service}}", "apiToken": "{{param:token}}"}},
		Params: []PresetParam{
			param("target", "Repository", "Репозиторий", placeholder, placeholder),
			optional(param("service", "Own server address", "Адрес своего сервера", "empty for the public service", "пусто — публичный сервис")),
			{Name: "token", Label: "Token to register the webhook", LabelRu: "Токен для регистрации вебхука", Optional: true, Secret: true,
				Hint: "optional: without it the page shows the address to paste", HintRu: "необязательно: без него страница покажет адрес, который нужно вставить"},
		}}
}

var catalogPresets = map[string]presetSet{
	// YouTrack by its REST API (the catalog entry youtrack).
	"youtrack": {Presets: []TriggerPreset{
		{ID: "assigned", Name: "Issues assigned to me", NameRu: "Задачи на мне",
			About: "a new unresolved issue for you, and a change of its state or assignee", AboutRu: "новая нерешённая задача на вас, смена её состояния или исполнителя",
			Recipe: rcp(R{"trigger": "issue.assigned", "path": "/issues", "every": "5m", "mode": "notify",
				"query": R{"query": "for: me #Unresolved sort by: updated desc", "$top": "50",
					"fields": "idReadable,summary,updated,reporter(login),updater(login),project(shortName),customFields(name,value(name,login))"},
				"id": "idReadable", "at": "updated", "title": "summary", "actor": "updater.login",
				"watch": []string{"updated"}, "facts": []string{"project.shortName"}})},
		{ID: "mentions", Name: "Mentions of me", NameRu: "Упоминания меня",
			About: "an issue or comment that mentions you", AboutRu: "задача или комментарий, где вас упомянули",
			Recipe: rcp(R{"trigger": "issue.mention", "path": "/issues", "every": "5m", "mode": "notify",
				"query": R{"query": "mentions: me sort by: updated desc", "$top": "30", "fields": "idReadable,summary,updated,updater(login)"},
				"id":    "idReadable", "at": "updated", "title": "summary", "actor": "updater.login", "watch": []string{"updated"}})},
		{ID: "project", Name: "Changes in a project", NameRu: "Изменения в проекте",
			About: "new and changed issues of one project", AboutRu: "новые и изменённые задачи одного проекта",
			Params: []PresetParam{param("project", "Project", "Проект", "its key, e.g. HRN", "ключ, например HRN")},
			Recipe: rcp(R{"trigger": "issue.changed", "path": "/issues", "every": "10m",
				"query": R{"query": "project: {{param:project}} sort by: updated desc", "$top": "50", "fields": "idReadable,summary,updated,updater(login)"},
				"id":    "idReadable", "at": "updated", "title": "summary", "actor": "updater.login", "watch": []string{"updated"}})},
	}},
	// YouTrack's built-in MCP server (also the team's plugin): search_issues answers issuesPage.
	"youtrack@mcp": {Signature: []string{"search_issues", "get_issue_comments", "get_issue_fields_schema"}, Presets: []TriggerPreset{
		{ID: "assigned", Name: "Issues assigned to me", NameRu: "Задачи на мне",
			About: "a new unresolved issue for you, and a change of its state or assignee", AboutRu: "новая нерешённая задача на вас, смена её состояния или исполнителя",
			Recipe: rcp(R{"trigger": "issue.assigned", "tool": "search_issues", "every": "5m", "mode": "notify",
				"args":  R{"query": "for: me #Unresolved sort by: updated desc", "limit": 20, "customFieldsToReturn": []string{"Type", "State", "Assignee"}},
				"items": "issuesPage", "id": "id", "at": "updatedAt", "title": "summary", "url": "url", "actor": "reporter",
				"watch": []string{"customFields.State", "customFields.Assignee"}, "facts": []string{"project", "customFields.State", "customFields.Type"}})},
		{ID: "mentions", Name: "Mentions of me", NameRu: "Упоминания меня",
			About: "an issue or comment that mentions you, and new activity on it", AboutRu: "задача или комментарий, где вас упомянули, и новое в ней",
			Recipe: rcp(R{"trigger": "issue.mention", "tool": "search_issues", "every": "5m", "mode": "notify",
				"args":  R{"query": "mentions: me sort by: updated desc", "limit": 20, "customFieldsToReturn": []string{"State"}},
				"items": "issuesPage", "id": "id", "at": "updatedAt", "title": "summary", "url": "url", "actor": "reporter",
				"watch": []string{"updatedAt"}, "facts": []string{"project", "customFields.State"}})},
		{ID: "project", Name: "Changes in a project", NameRu: "Изменения в проекте",
			About: "new issues of a project and a change of their state", AboutRu: "новые задачи проекта и смена их состояния",
			Params: []PresetParam{param("project", "Project", "Проект", "its key, e.g. HRN", "ключ, например HRN")},
			Recipe: rcp(R{"trigger": "issue.changed", "tool": "search_issues", "every": "10m",
				"args":  R{"query": "project: {{param:project}} sort by: updated desc", "limit": 20, "customFieldsToReturn": []string{"Type", "State", "Assignee"}},
				"items": "issuesPage", "id": "id", "at": "updatedAt", "title": "summary", "url": "url", "actor": "reporter",
				"watch": []string{"customFields.State", "customFields.Assignee"}, "facts": []string{"customFields.State", "customFields.Assignee"}})},
	}},

	// Jira by the Atlassian remote MCP server (searchJiraIssuesUsingJql; cloudId takes the site's host too).
	"atlassian": {Presets: []TriggerPreset{
		{ID: "jira-assigned", Name: "Jira: issues assigned to me", NameRu: "Jira: задачи на мне",
			About: "a new issue for you and a change of its status", AboutRu: "новая задача на вас и смена её статуса",
			Params: []PresetParam{param("site", "Site", "Сайт", "your-company.atlassian.net", "your-company.atlassian.net")},
			Recipe: rcp(R{"trigger": "issue.assigned", "tool": "searchJiraIssuesUsingJql", "every": "5m", "mode": "notify",
				"args": R{"cloudId": "{{param:site}}", "jql": "assignee = currentUser() AND resolution = Unresolved AND updated >= -14d ORDER BY updated DESC",
					"maxResults": 50, "fields": []string{"summary", "status", "updated", "reporter", "project"}},
				"items": "issues|data.issues", "id": "key", "at": "fields.updated", "title": "fields.summary", "actor": "fields.reporter.displayName",
				"watch": []string{"fields.status.name"}, "facts": []string{"fields.project.key", "fields.status.name"}})},
		{ID: "jira-watched", Name: "Jira: changes of issues I watch", NameRu: "Jira: изменения задач, за которыми слежу",
			About: "an issue you watch or reported changed (comments too)", AboutRu: "изменилась задача, за которой вы следите или которую создали (и комментарии)",
			Params: []PresetParam{param("site", "Site", "Сайт", "your-company.atlassian.net", "your-company.atlassian.net")},
			Recipe: rcp(R{"trigger": "issue.changed", "tool": "searchJiraIssuesUsingJql", "every": "10m",
				"args": R{"cloudId": "{{param:site}}", "jql": "(watcher = currentUser() OR reporter = currentUser()) AND updated >= -3d ORDER BY updated DESC",
					"maxResults": 50, "fields": []string{"summary", "status", "updated", "project"}},
				"items": "issues|data.issues", "id": "key", "at": "fields.updated", "title": "fields.summary",
				"watch": []string{"fields.updated"}, "facts": []string{"fields.project.key", "fields.status.name"}})},
	}},

	// Linear's remote MCP server: list_issues with assignee "me", newest change first.
	"linear": {Presets: []TriggerPreset{
		{ID: "assigned", Name: "Issues assigned to me", NameRu: "Задачи на мне",
			About: "a new issue for you and a change of its status", AboutRu: "новая задача на вас и смена её статуса",
			Recipe: rcp(R{"trigger": "issue.assigned", "tool": "list_issues", "every": "5m", "mode": "notify",
				"args":  R{"assignee": "me", "orderBy": "updatedAt", "limit": 50},
				"items": "issues|nodes|data", "id": "id", "at": "updatedAt", "title": "title", "url": "url",
				"watch": []string{"status"}, "facts": []string{"identifier", "status", "team"}})},
		{ID: "team", Name: "Changes in a team", NameRu: "Изменения в команде",
			About: "new and changed issues of one team", AboutRu: "новые и изменённые задачи одной команды",
			Params: []PresetParam{param("team", "Team", "Команда", "its name or key", "название или ключ")},
			Recipe: rcp(R{"trigger": "issue.changed", "tool": "list_issues", "every": "10m",
				"args":  R{"team": "{{param:team}}", "orderBy": "updatedAt", "limit": 50},
				"items": "issues|nodes|data", "id": "id", "at": "updatedAt", "title": "title", "url": "url",
				"watch": []string{"updatedAt"}, "facts": []string{"identifier", "status"}})},
	}},

	// GitHub's remote MCP server; the webhook beside it for one repository.
	"github": {Presets: []TriggerPreset{
		{ID: "notifications", Name: "Notifications: mentions, reviews, assignments", NameRu: "Уведомления: упоминания, ревью, назначения",
			About: "what GitHub notifies you of; the reason (mention, review_requested, assign, ci_activity) is a fact", AboutRu: "то, о чём уведомляет GitHub; причина (mention, review_requested, assign, ci_activity) — в фактах",
			Recipe: rcp(R{"trigger": "notification.new", "tool": "list_notifications", "every": "5m", "mode": "notify",
				"args":  R{"filter": "default", "since": "{{cursor}}"},
				"items": "|notifications|items", "id": "id", "at": "updated_at", "cursor": "updated_at", "title": "subject.title",
				"watch": []string{"updated_at"}, "facts": []string{"reason", "subject.type", "repository.full_name"}})},
		{ID: "review-requested", Name: "Pull requests waiting for my review", NameRu: "Пул-реквесты, ждущие моего ревью",
			Recipe: rcp(R{"trigger": "pull.review", "tool": "search_pull_requests", "every": "10m", "mode": "notify",
				"args":  R{"query": "is:open is:pr review-requested:@me", "perPage": 30},
				"items": "items", "id": "id", "at": "updated_at", "title": "title", "url": "html_url", "actor": "user.login",
				"watch": []string{"updated_at"}})},
		{ID: "assigned", Name: "Issues assigned to me", NameRu: "Задачи на мне",
			Recipe: rcp(R{"trigger": "issue.assigned", "tool": "search_issues", "every": "10m",
				"args":  R{"query": "is:open is:issue assignee:@me", "perPage": 30},
				"items": "items", "id": "id", "at": "updated_at", "title": "title", "url": "html_url", "actor": "user.login",
				"watch": []string{"state"}})},
		gitWebhook("repo-webhook", "github", "Repository events (webhook)", "События репозитория (вебхук)",
			"pull requests opened and merged, reviews, failed checks, comments, assignments — sent by GitHub at once",
			"открытые и влитые пул-реквесты, ревью, упавшие проверки, комментарии, назначения — GitHub шлёт сразу", "owner/repo or org:<name>",
			[]string{"pr.opened", "pr.merged", "review.submitted", "ci.failed", "comment.created", "issue.assigned"}),
	}},

	// GitLab: its events come by a webhook (the remote MCP server lists no events of its own).
	"gitlab": {Presets: []TriggerPreset{
		gitWebhook("project-webhook", "gitlab", "Merge requests, pipelines, comments (webhook)", "MR, пайплайны, комментарии (вебхук)",
			"merge requests opened and merged, failed pipelines and jobs, comments and mentions, assignments — sent by GitLab at once",
			"открытые и влитые MR, упавшие пайплайны и джобы, комментарии и упоминания, назначения — GitLab шлёт сразу", "group/project or group:<path>",
			[]string{"pr.opened", "pr.merged", "ci.failed", "ci.job_failed", "comment.created", "issue.assigned"}),
	}},

	// Gmail (the catalog entry gmail, a local server over the Gmail API): list_messages by a search.
	"gmail": {Presets: []TriggerPreset{
		{ID: "inbox", Name: "New mail in the inbox", NameRu: "Новые письма во входящих",
			About: "every new message of the inbox (a Gmail search narrows it)", AboutRu: "каждое новое письмо во входящих (поиск Gmail сужает)",
			Params: []PresetParam{optional(param("query", "Gmail search", "Поиск Gmail", "e.g. from:boss@example.com or is:important", "например from:boss@example.com или is:important"))},
			Recipe: rcp(R{"trigger": "email.new", "tool": "list_messages", "every": "5m", "mode": "digest",
				"args":  R{"q": "in:inbox newer_than:2d {{param:query}}", "maxResults": 50},
				"items": "messages", "id": "id", "thread": "threadId"})},
		{ID: "unread-important", Name: "Unread important mail", NameRu: "Непрочитанные важные письма",
			Recipe: rcp(R{"trigger": "email.important", "tool": "list_messages", "every": "5m", "mode": "notify",
				"args":  R{"q": "in:inbox is:unread is:important newer_than:2d", "maxResults": 30},
				"items": "messages", "id": "id", "thread": "threadId"})},
	}},

	// Google Calendar (local server): updated_min polls only what changed; cancelled meetings come with status.
	"google-calendar": {Presets: []TriggerPreset{
		{ID: "changes", Name: "New and changed meetings", NameRu: "Новые и изменённые встречи",
			About: "an invitation, a moved or cancelled meeting", AboutRu: "приглашение, перенос или отмена встречи",
			Params: []PresetParam{withDefault(param("calendar", "Calendar", "Календарь", "primary or a calendar id", "primary или id календаря"), "primary")},
			Recipe: rcp(R{"trigger": "meeting.changed", "tool": "list_events", "every": "10m", "mode": "notify",
				"args": R{"calendar_id": "{{param:calendar}}", "updated_min": "{{cursor|24h}}", "show_deleted": true,
					"single_events": true, "max_results": 100},
				"items": "items", "id": "id", "at": "updated", "cursor": "updated", "title": "summary", "url": "htmlLink",
				"actor": "organizer.email", "watch": []string{"start.dateTime", "status"}, "facts": []string{"start.dateTime", "status"}})},
	}},

	// Slack (local server slack-mcp-server): it answers CSV, the script reads it.
	"slack": {Presets: []TriggerPreset{
		{ID: "channel", Name: "New messages in a channel", NameRu: "Новые сообщения в канале",
			Params: []PresetParam{param("channel", "Channel", "Канал", "#general, @user_dm or C0123…", "#general, @user_dm или C0123…")},
			Recipe: rcp(R{"trigger": "message.new", "tool": "conversations_history", "every": "5m",
				"args": R{"channel_id": "{{param:channel}}", "limit": "1d"}, "script": slackCSV,
				"id": "MsgID", "at": "Time", "title": "Text", "actor": "UserName", "thread": "ThreadTs"}), Unmarked: true},
		{ID: "mentions", Name: "Messages that mention me", NameRu: "Сообщения с упоминанием меня",
			Params: []PresetParam{param("me", "Your handle", "Ваш ник", "@your.name", "@your.name")},
			Recipe: rcp(R{"trigger": "message.mention", "tool": "conversations_search_messages", "every": "5m", "mode": "notify",
				"args": R{"search_query": "{{param:me}}", "filter_date_after": "Yesterday", "limit": 50}, "script": slackCSV,
				"id": "MsgID", "at": "Time", "title": "Text", "actor": "UserName", "thread": "ThreadTs", "facts": []string{"Channel"}}), Unmarked: true},
	}},

	// Mattermost by its API (the entry mattermost; Time of CU too): channels' last_post_at, mention_count, posts since.
	"mattermost": {Presets: []TriggerPreset{
		{ID: "channels", Name: "New messages in my channels", NameRu: "Новые сообщения в моих каналах",
			About: "a channel or direct chat of the team got a new message", AboutRu: "в канале или личке команды появилось новое сообщение",
			Params: []PresetParam{param("team_id", "Team id", "id команды", "GET /users/me/teams", "GET /users/me/teams")},
			Recipe: rcp(R{"trigger": "channel.message", "path": "/users/me/teams/{{param:team_id}}/channels", "every": "5m",
				"id": "id", "title": "display_name", "watch": []string{"last_post_at"}})},
		{ID: "mentions", Name: "Mentions of me", NameRu: "Упоминания меня",
			About: "the count of your unread mentions in a channel grew", AboutRu: "в канале выросло число непрочитанных упоминаний",
			Params: []PresetParam{param("team_id", "Team id", "id команды", "GET /users/me/teams", "GET /users/me/teams")},
			Recipe: rcp(R{"trigger": "channel.mention", "path": "/users/me/teams/{{param:team_id}}/channels/members", "every": "5m", "mode": "notify",
				"id": "channel_id", "watch": []string{"mention_count"}})},
		{ID: "channel-posts", Name: "Messages of one channel or direct chat", NameRu: "Сообщения одного канала или лички",
			About: "every new message with its author and text", AboutRu: "каждое новое сообщение с автором и текстом",
			Params: []PresetParam{param("channel_id", "Channel id", "id канала", "a direct chat: GET /users/me/channels, type D", "личка: GET /users/me/channels, тип D")},
			Recipe: rcp(R{"trigger": "message.new", "path": "/channels/{{param:channel_id}}/posts", "every": "5m", "mode": "notify",
				"query": R{"since": "{{cursor}}", "per_page": "100"},
				"items": "posts", "id": "id", "at": "create_at", "cursor": "create_at", "actor": "user_id", "title": "message", "thread": "root_id"})},
	}},
	"mattermost-mcp": {Presets: []TriggerPreset{
		{ID: "channel-posts", Name: "Messages of one channel or direct chat", NameRu: "Сообщения одного канала или лички",
			Params: []PresetParam{param("channel_id", "Channel id", "id канала", "list_channels gives it", "его даёт list_channels")},
			Recipe: rcp(R{"trigger": "message.new", "tool": "get_channel_posts", "every": "5m", "mode": "notify",
				"args":  R{"channel_id": "{{param:channel_id}}", "since": "{{cursor:number}}"},
				"items": "posts", "id": "id", "at": "create_at", "cursor": "create_at", "actor": "user_id", "title": "message", "thread": "root_id"})},
	}},

	// Notion's remote MCP server: its search, newest edits first.
	"notion": {Presets: []TriggerPreset{
		{ID: "edited", Name: "Edited pages", NameRu: "Изменённые страницы",
			About: "a page found by the search was created or edited", AboutRu: "страница из поиска создана или изменена",
			Params: []PresetParam{param("query", "Search", "Поиск", "words of the pages to follow", "слова страниц, за которыми следить")},
			Recipe: rcp(R{"trigger": "page.changed", "tool": "notion-search", "every": "15m",
				"args":  R{"query": "{{param:query}}"},
				"items": "results|pages|data", "id": "id", "at": "timestamp", "title": "title", "url": "url", "watch": []string{"timestamp"}})},
	}},

	// Twenty CRM by its REST API (the entry twenty).
	"twenty": {Presets: append(twentyREST(), twentyWebhook)},
	// Twenty's own MCP server (also the team's plugin): one gateway, execute_tool in front of the CRUD tools.
	"twenty@mcp": {Signature: []string{"execute_tool", "learn_tools", "get_tool_catalog", "list_object_metadata_names"}, Presets: append(twentyMCP(), twentyWebhook)},

	// ЮKassa by its API: the payments and refunds lists, newest first; HTTP notifications by the webhook.
	"yookassa": {Presets: []TriggerPreset{
		{ID: "payments", Name: "Payments", NameRu: "Платежи",
			About: "a new payment and a change of its status (succeeded, canceled, waiting_for_capture)", AboutRu: "новый платёж и смена его статуса (succeeded, canceled, waiting_for_capture)",
			Recipe: rcp(R{"trigger": "payment.new", "path": "/payments", "every": "5m", "mode": "notify", "query": R{"limit": "100"},
				"items": "items", "id": "id", "at": "created_at", "title": "description", "watch": []string{"status"},
				"facts": []string{"status", "amount.value", "amount.currency", "payment_method.type"}})},
		{ID: "refunds", Name: "Refunds", NameRu: "Возвраты",
			Recipe: rcp(R{"trigger": "refund.new", "path": "/refunds", "every": "10m", "mode": "notify", "query": R{"limit": "100"},
				"items": "items", "id": "id", "at": "created_at", "title": "description", "watch": []string{"status"},
				"facts": []string{"status", "amount.value", "amount.currency", "payment_id"}})},
		{ID: "notifications", Name: "HTTP notifications (webhook)", NameRu: "HTTP-уведомления (вебхук)",
			About:   "payment.succeeded, payment.canceled, refund.succeeded at once: paste the address into the shop's Integration → HTTP notifications",
			AboutRu: "payment.succeeded, payment.canceled, refund.succeeded сразу: вставьте адрес в «Интеграция → HTTP-уведомления» магазина",
			Webhook: &WebhookPreset{Preset: "json", Values: map[string]string{"auth": "path", "titleField": "event"},
				Kinds: []string{"payment.succeeded", "payment.canceled", "refund.succeeded"}}},
	}},

	// Keyless sources: a search followed by its newest results.
	"hackernews": {Presets: []TriggerPreset{
		{ID: "new-stories", Name: "New stories on a topic", NameRu: "Новые истории по теме",
			About: "every new Hacker News story that matches the words", AboutRu: "каждая новая история Hacker News по этим словам",
			Params: []PresetParam{param("query", "Words", "Слова", "e.g. model context protocol", "например model context protocol")},
			Recipe: rcp(R{"trigger": "story.new", "path": "/search_by_date", "every": "30m",
				"query": R{"query": "{{param:query}}", "tags": "story", "hitsPerPage": "30"},
				"items": "hits", "id": "objectID", "at": "created_at", "title": "title", "url": "url", "actor": "author",
				"facts": []string{"points", "num_comments"}})},
	}},
	"openalex": {Presets: []TriggerPreset{
		{ID: "new-works", Name: "New papers on a topic", NameRu: "Новые статьи по теме",
			About: "every newly published work that matches the search", AboutRu: "каждая новая опубликованная работа по этому поиску",
			Params: []PresetParam{param("query", "Search", "Поиск", "e.g. model context protocol", "например model context protocol")},
			Recipe: rcp(R{"trigger": "paper.new", "path": "/works", "every": "6h",
				"query": R{"filter": `title_and_abstract.search:"{{param:query}}"`, "sort": "publication_date:desc", "per-page": "25"},
				"items": "results", "id": "id", "at": "publication_date", "title": "display_name", "url": "doi",
				"facts": []string{"publication_year", "type"}})},
	}},

	// Т-Бизнес: the statement of an account; an operation is an event, its direction a fact.
	"tbank-business": {Presets: []TriggerPreset{
		{ID: "statement", Name: "Account operations", NameRu: "Операции по счёту",
			About: "every incoming and outgoing operation of the account", AboutRu: "каждое поступление и списание по счёту",
			Params: []PresetParam{param("account", "Account number", "Номер счёта", "20 digits", "20 цифр")},
			Recipe: rcp(R{"trigger": "operation.new", "path": "/v1/statement", "every": "15m", "mode": "notify",
				"query": R{"accountNumber": "{{param:account}}", "from": "{{cursor|72h}}"},
				"items": "operations|data.operations", "id": "operationId", "at": "operationDate", "cursor": "operationDate",
				"title": "payPurpose", "actor": "counterParty.name",
				"facts": []string{"typeOfOperation", "operationAmount", "category", "counterParty.inn"}})},
	}},
}

// twentyWebhook: Twenty posts record events to a webhook made in Settings → APIs & Webhooks (or create_webhook).
var twentyWebhook = TriggerPreset{ID: "webhook", Name: "Record events (webhook)", NameRu: "События записей (вебхук)",
	About:   "person, company, opportunity and task created, updated or deleted, at once: paste the address into Settings → APIs & Webhooks",
	AboutRu: "создание, изменение и удаление людей, компаний, сделок и задач сразу: вставьте адрес в «Настройки → APIs & Webhooks»",
	Webhook: &WebhookPreset{Preset: "json", Values: map[string]string{"auth": "path", "titleField": "eventName"},
		Kinds: []string{"opportunity.updated", "person.created", "task.created"}}}

// twentyObjects are the objects the Twenty presets follow: the REST list, the CRUD tool, the fields.
var twentyObjects = []struct {
	id, name, nameRu, object, tool, trigger, title string
	sel, watch, facts                              []string
}{
	{"deals", "Deals: new and moved stages", "Сделки: новые и смена стадии", "opportunities", "find_many_opportunities", "deal.new", "name",
		[]string{"id", "name", "stage", "amount", "updatedAt", "createdAt", "closeDate", "companyId"}, []string{"stage"}, []string{"stage", "amount.amountMicros", "amount.currencyCode"}},
	{"tasks", "Tasks: new, status and assignee", "Задачи: новые, статус и исполнитель", "tasks", "find_many_tasks", "task.new", "title",
		[]string{"id", "title", "status", "assigneeId", "dueAt", "updatedAt", "createdAt"}, []string{"status", "assigneeId", "dueAt"}, []string{"status"}},
	{"people", "New people (leads)", "Новые люди (лиды)", "people", "find_many_people", "person.new", "name.firstName",
		[]string{"id", "name", "emails", "companyId", "createdAt", "updatedAt"}, nil, []string{"emails.primaryEmail"}},
}

func twentyREST() []TriggerPreset {
	out := make([]TriggerPreset, 0, len(twentyObjects))
	for _, o := range twentyObjects {
		r := R{"trigger": o.trigger, "path": "/" + o.object, "every": "10m",
			"query": R{"order_by": "updatedAt[DescNullsLast]", "limit": "60"},
			"items": "data." + o.object, "id": "id", "at": "createdAt", "title": o.title}
		if o.watch != nil {
			r["watch"] = o.watch
		}
		r["facts"] = o.facts
		out = append(out, TriggerPreset{ID: o.id, Name: o.name, NameRu: o.nameRu, Recipe: rcp(r)})
	}
	return out
}

func twentyMCP() []TriggerPreset {
	out := make([]TriggerPreset, 0, len(twentyObjects))
	for _, o := range twentyObjects {
		r := R{"trigger": o.trigger, "tool": o.tool, "via": twentyGateway, "every": "10m",
			"args":  R{"select": o.sel, "orderBy": []R{{"updatedAt": "DescNullsLast"}}, "limit": 60},
			"items": "result.records", "id": "id", "at": "createdAt", "title": o.title}
		if o.watch != nil {
			r["watch"] = o.watch
		}
		r["facts"] = o.facts
		// execute_tool is not marked read-only: a find_many_ tool behind it only reads.
		out = append(out, TriggerPreset{ID: o.id, Name: o.name, NameRu: o.nameRu, Recipe: rcp(r), Unmarked: true})
	}
	return out
}

// slackCSV reads slack-mcp-server's CSV answer: a header row, quoted cells, the last row may be only a cursor.
const slackCSV = `(answer) => {
  const text = typeof answer === "string" ? answer : "";
  const rows = []; let row = [], cell = "", q = false;
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (q) { if (c === '"') { if (text[i + 1] === '"') { cell += '"'; i++; } else q = false; } else cell += c; continue; }
    if (c === '"') q = true; else if (c === ",") { row.push(cell); cell = ""; }
    else if (c === "\n") { row.push(cell); rows.push(row); row = []; cell = ""; } else if (c !== "\r") cell += c;
  }
  if (cell !== "" || row.length) { row.push(cell); rows.push(row); }
  if (rows.length < 2) return { items: [] };
  const head = rows[0];
  const items = rows.slice(1).map(r => Object.fromEntries(head.map((h, i) => [h, r[i] || ""]))).filter(o => o.MsgID);
  return { items };
}`
