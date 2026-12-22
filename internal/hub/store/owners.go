package store

// DataOwner is where a kind of data is made and changed: the one place whose word decides what the data is.
type DataOwner string

const (
	// OwnerMachine: a machine's runtime has the original and the hub keeps a copy of it.
	OwnerMachine DataOwner = "machine"
	// OwnerHub: the hub's database is the only place the data is.
	OwnerHub DataOwner = "hub"
	// OwnerOutside: a service outside (a model provider, a code host, a server provider) has the original and the hub
	// keeps what it read there.
	OwnerOutside DataOwner = "outside"
)

// HistoryDeletedKeep names the setting that says how long the hub keeps the copy of a chat deleted on its machine.
const HistoryDeletedKeep = "HUB_HISTORY_DELETED_DAYS"

// DataKind is one kind of data in the hub's database: its tables, its owner, how long the hub keeps it, and what
// becomes of the hub's rows when the owner deletes the original.
type DataKind struct {
	Name   string
	Tables []string
	Owner  DataOwner
	// Keep is how long a row lives. "no term" is a fact, not a decision: nothing removes the rows by age.
	Keep string
	// OwnerDeletes is what happens in the hub when the owner deletes the original; for the hub's own data, what a
	// delete in the hub does.
	OwnerDeletes string
}

// DataKinds is the register of the data in the hub's database (docs/hub/data-owners.md). Every table of the schema is
// in exactly one kind: a new table is added here with its owner and its term, or the tests fail. The register covers
// the tables of this database only; the blobs of spaces and the documents' store have terms of their own.
var DataKinds = []DataKind{
	{Name: "chat history", Owner: OwnerMachine,
		Tables:       []string{"history_conversations", "history_turns", "history_entries", "history_cursors", "chat_work"},
		Keep:         "while the chat is on its machine; the copy of a deleted chat for " + HistoryDeletedKeep + " (30 days)",
		OwnerDeletes: "the runtime's conversation_removed marks the copy (deleted_at) and readers stop seeing it at once; after the term the sweep removes the chat with its turns, entries, channel cursor and the review drafts of it (history.Sweeper)"},
	{Name: "sidebar layout", Owner: OwnerHub, Tables: []string{"history_sidebars"},
		Keep: "no term", OwnerDeletes: "one document per person, replaced on every write; nothing removes it"},
	{Name: "review drafts", Owner: OwnerHub, Tables: []string{"review_notes"},
		Keep: "no term", OwnerDeletes: "the person removes a note on the review page or sends the review, which clears its notes; when the chat leaves the hub (history.Sweeper, after its term) its drafts go with it"},
	{Name: "spend", Owner: OwnerMachine,
		Tables:       []string{"usage_calls", "usage_rollup_hour", "usage_session_sums", "usage_quarantine", "tool_usage_day", "ingest_cursors", "agent_sessions", "agent_session_mrs", "session_facts"},
		Keep:         "no term",
		OwnerDeletes: "a machine never takes a fact back: what was pulled stays as the account of the spend, also after the machine is gone"},
	{Name: "agent memory", Owner: OwnerMachine, Tables: []string{"memory_notes"},
		Keep:         "no term; a deleted note stays as an empty tombstone",
		OwnerDeletes: "the note's row is emptied and marked deleted so the person's other machines learn of it; the tombstone is never removed"},
	{Name: "chat attachments", Owner: OwnerMachine, Tables: []string{"upload_refs", "upload_owners"},
		Keep: "no term", OwnerDeletes: "nothing: the rows and the blobs they name stay after the chat or the machine is deleted"},
	{Name: "answers worked out from a design revision", Owner: OwnerHub, Tables: []string{"design_derived"},
		Keep:         "the newest revisions of a project; older rows go as new revisions come",
		OwnerDeletes: "nothing of the person's: the rows are a cache of the project's own files and are worked out again"},
	{Name: "who edits a design project now", Owner: OwnerHub, Tables: []string{"design_edit_leases"},
		Keep:         "one row per project, replaced by the next editor; it is advisory and runs out by itself",
		OwnerDeletes: "the row goes with the space; it names the person and the machine only while they hold the lease"},
	{Name: "design pictures to draw without the machine", Owner: OwnerHub, Tables: []string{"design_render_jobs"},
		Keep:         "24 hours after a job is queued",
		OwnerDeletes: "the rows go with the space; a job names the project, the board and the machine's owner, and the picture it makes lands in the space's store"},
	{Name: "comments waiting for the agent while the machine is off", Owner: OwnerHub, Tables: []string{"design_agent_comments"},
		Keep:         "until the machine takes the comment, 7 days at most",
		OwnerDeletes: "the rows go with the machine's space; a row names the project, the comment and the person who called the agent, not the comment's text"},
	{Name: "chat snapshots shared with the space", Owner: OwnerMachine, Tables: []string{"chat_shares"},
		Keep:         "until the snapshot's own date; the row stays as a tombstone of an ended one",
		OwnerDeletes: "the author ends it: the row is marked revoked at once and the page is no longer served"},
	{Name: "messages waiting for a machine", Owner: OwnerHub, Tables: []string{"offline_prompts", "offline_chats"},
		Keep:         "until delivered or failed, then removed by the outbox's sweep",
		OwnerDeletes: "the person withdraws a queued message and the row is deleted"},
	{Name: "dictation recordings", Owner: OwnerHub, Tables: []string{"voice_takes"},
		Keep: "audio 30 days, text no term", OwnerDeletes: "the person deletes a take and the row is deleted"},
	{Name: "moves from the old gateway", Owner: OwnerHub, Tables: []string{"llm_import_runs"},
		Keep: "no term", OwnerDeletes: "a record of a one-time run of `hub import-llm` (HRN-1166); nothing removes it"},
	{Name: "machines", Owner: OwnerHub,
		Tables: []string{"machines", "machine_access", "machine_trust", "machine_env", "machine_managed", "machine_budgets",
			"machine_ops", "machine_links", "agent_connections", "registration_codes", "space_ssh_keys"},
		Keep:         "while the machine is registered; registration codes a day past their expiry",
		OwnerDeletes: "removing a machine deletes its access, trust and environment rows; its other rows stay"},
	{Name: "debug openings", Owner: OwnerHub, Tables: []string{"machine_debug_openings"},
		Keep:         "no term: it is the record of who read whose work and why",
		OwnerDeletes: "nothing: the machine's owner sees the record and cannot erase it, nor can the person who opened"},
	{Name: "what a machine reports about itself", Owner: OwnerMachine,
		Tables:       []string{"machine_hw", "machine_cards", "machine_projects", "machine_resources", "machine_resource_conflicts", "machine_metrics_5m", "machine_provider_limits", "env_state", "env_runs", "env_apply_pending"},
		Keep:         "the last report replaces the one before; metrics and setup runs are trimmed by age; a provider window is the last reading",
		OwnerDeletes: "nothing: the last report stays after the machine is gone"},
	{Name: "moves of a machine's data", Owner: OwnerHub, Tables: []string{"migration_runs", "migration_objects"},
		Keep: "no term", OwnerDeletes: "nothing: the journal of a move stays"},
	{Name: "accounts and sign-in", Owner: OwnerHub,
		Tables:       []string{"users", "identities", "passkeys", "sessions", "auth_challenges", "auth_events", "person_settings"},
		Keep:         "sessions and challenges until they expire; sign-in events 180 days; the rest no term",
		OwnerDeletes: "an account is switched off, not deleted: its sessions end and its rows stay"},
	{Name: "personal tokens of apps", Owner: OwnerHub, Tables: []string{"api_tokens"},
		Keep:         "until the token expires or is revoked; a revoked or expired row is removed 30 days later",
		OwnerDeletes: "the person revokes a token in the hub's settings: it stops working at once and the row stays until the sweep"},
	{Name: "devices of a person", Owner: OwnerHub, Tables: []string{"devices", "device_links"},
		Keep:         "until the person disconnects the device; who holds its link until the lease runs out",
		OwnerDeletes: "the person disconnects a device in the hub or in the app: its link closes, the app forgets its key"},
	{Name: "desktop device requests", Owner: OwnerHub, Tables: []string{"desktop_requests"},
		Keep:         "requests expire after 10 minutes; expired rows are pruned as new requests arrive",
		OwnerDeletes: "deleting the person or the machine cascades its requests; deleting the machine's space removes them with the machine"},
	{Name: "workspace access requests", Owner: OwnerHub, Tables: []string{"machine_workspace_requests"},
		Keep:         "one per machine until trusted, reassigned, moved or revoked",
		OwnerDeletes: "deleting the user, machine or space removes the request"},
	{Name: "administrative read markers", Owner: OwnerHub, Tables: []string{"admin_notification_reads"},
		Keep:         "one opaque marker per reader and item, no term",
		OwnerDeletes: "unreading removes the marker, deleting the user removes all their markers"},
	{Name: "notices of a person", Owner: OwnerHub, Tables: []string{"notice_items", "notice_settings"},
		Keep:         "the notices the person did not take away; their switches no term",
		OwnerDeletes: "the person reads or takes a notice away on any device: it leaves their list everywhere"},
	{Name: "message references for a person's case facts", Owner: OwnerHub, Tables: []string{"dot_fact_origins"},
		Keep:         "until the person rolls back the review or deletes the case or fact",
		OwnerDeletes: "deleting the person, the case or the fact cascades the reference"},
	{Name: "proactive agent dot of a person", Owner: OwnerHub, Tables: []string{"dot_watch_items", "dot_item_links", "dot_messages", "dot_worker_runs", "dot_worker_timeouts", "dot_provider_holds", "dot_settings", "dot_scout_sources", "dot_case_entities", "dot_case_state", "dot_case_members", "dot_case_keys", "dot_case_facts", "dot_case_log", "dot_case_events", "dot_case_marks", "dot_expectations", "dot_expectation_versions", "dot_expectation_events", "dot_watchers", "dot_watcher_firings", "dot_connection_cards", "dot_watcher_effects", "dot_routines", "dot_thread_chats", "dot_replays", "dot_rules", "dot_costs", "dot_feedback", "dot_questions", "dot_knowledge", "dot_user_profiles", "dot_card_tags", "dot_model_chains", "dot_provider_breakers", "dot_run_evidence", "dot_sources", "dot_edges", "dot_memory_review", "dot_episodes", "dot_decisions"},
		Keep:         "fired reminders 14 days (TTL); cases, links, messages and settings until deleted by the person; worker runs 15m active timeout",
		OwnerDeletes: "deleting a watch item cascades its links; pausing cancels queued runs"},
	{Name: "journal of events", Owner: OwnerHub, Tables: []string{"bus_events", "bus_event_content", "bus_subscriptions", "bus_seq", "bus_triggers", "bus_event_types", "bus_emit_limits"},
		Keep:         "an event 30 days (HUB_EVENT_BUS_RETENTION), then swept; a subscription until it is dropped; the counter no term",
		OwnerDeletes: "an event carries no text, only that something happened and where to read it; the text of a chat message is the exception, a sealed row of bus_event_content (a key of its owner, 14 days at most) that the person erases at any time (DELETE …/events/content) and that goes with its connection; the sweep removes an event after its term, and dropping a subscription removes its row"},
	{Name: "connections the hub keeps", Owner: OwnerHub, Tables: []string{"connections", "connection_bindings", "sources", "source_versions", "source_state", "executor_beats", "connection_tools", "connection_calls", "hook_spool", "hook_seen", "hook_aliases", "connection_oauth", "connection_oauth_flows"},
		Keep:         "a connection, its sources and their state until the person removes them; a machine's beat until the machine goes; a webhook body until its holder consumes it, 72 h at most; a delivery's key 72 h",
		OwnerDeletes: "removing a connection removes its sources, versions, state and binding; no text of an event is kept, the memo of a source and a webhook body waiting for its holder are sealed with a key of its owner; an organization may keep no bodies at all (hooks.nospool)"},
	{Name: "trigger templates of organizations", Owner: OwnerHub, Tables: []string{"trigger_templates", "trigger_template_versions", "trigger_rollouts"},
		Keep:         "a template and its versions until an administrator removes it (the row stays marked, the versions stay for the journal); a member's rollout while the member is in the scope",
		OwnerDeletes: "an administrator removes the template: every member's source of it stops and the rollout goes; a member switches it off for themselves at any time"},
	{Name: "search index", Owner: OwnerHub, Tables: []string{"search_docs"},
		Keep:         "as long as the record it indexes: written and removed with the store",
		OwnerDeletes: "deleting a design, an app or a document removes its row; a deleted space takes its rows"},
	{Name: "spaces, organizations and roles", Owner: OwnerHub,
		Tables: []string{"spaces", "memberships", "orgs", "teams", "team_members", "role_grants", "invites", "invite_team",
			"invite_uses", "org_features", "org_changes", "org_signals", "limit_rules", "audit_events"},
		Keep:         "no term; the lines of the audit journal for HUB_AUDIT_DAYS when it is set (it is not by default)",
		OwnerDeletes: "a person who leaves a space loses the membership, roles, limits and access rows of that space; the audit trail stays"},
	{Name: "environment and catalog", Owner: OwnerHub,
		Tables: []string{"catalog_items", "env_entries", "env_groups", "env_presets", "env_person_group", "env_person_off", "env_proposals"},
		Keep:   "no term; a proposal of an agent that nobody decided is dropped after its term", OwnerDeletes: "deleting an item, a group or a preset deletes its row"},
	{Name: "machine identities", Owner: OwnerHub, Tables: []string{"tbot_joins"},
		Keep:         "no term: a request stays as the record of who approved which key; the token itself lives in the cluster",
		OwnerDeletes: "a revoke deletes the token in the cluster and keeps the row as revoked; a deleted machine or space takes its rows"},
	{Name: "builders and heavy jobs", Owner: OwnerHub, Tables: []string{"machine_builders", "heavy_jobs"},
		Keep:         "a builder's role while the machine exists; a job's row 30 days after it ended, its files on the hub's disk 24 hours after",
		OwnerDeletes: "a job is cancelled by the person who started it and swept later; a deleted machine or space takes its rows"},
	{Name: "provider accounts", Owner: OwnerOutside,
		Tables:       []string{"accounts", "account_grants", "account_balances", "account_windows", "account_window_cycles"},
		Keep:         "no term; a balance or a window is the last one read",
		OwnerDeletes: "nothing is read back as deleted: the last reading stays"},
	{Name: "prices and rates", Owner: OwnerOutside, Tables: []string{"prices", "currency_rates"},
		Keep: "no term: a call is priced by the row in effect at its time", OwnerDeletes: "nothing"},
	{Name: "merge requests and efficiency", Owner: OwnerOutside,
		Tables: []string{"merged_mrs", "eff_source_facts", "eff_source_state", "eff_pulse", "eff_regression_alerts"},
		Keep:   "no term", OwnerDeletes: "nothing: a fact collected once stays"},
	{Name: "evaluation of the harness", Owner: OwnerHub,
		Tables: []string{"eval_arms", "eval_tasks", "eval_suites", "eval_schedules", "eval_batches", "eval_runs", "eval_checks"},
		Keep:   "no term: the runs are the history the efficiency screen compares by", OwnerDeletes: "nothing: a verdict once given stays; a schedule is switched off, not deleted"},
	{Name: "servers at a provider", Owner: OwnerOutside, Tables: []string{"provider_servers", "provider_ops"},
		Keep: "no term", OwnerDeletes: "the hub's own operation removes a server at the provider and records it; the rows stay"},
	{Name: "automation reply approval", Owner: OwnerHub, Tables: []string{"automation_reply_consents"},
		Keep: "until the rule changes, the owner revokes approval or the rule is removed", OwnerDeletes: "deleting the rule or its owner removes the consent"},
	{Name: "automation reply receipts", Owner: OwnerHub, Tables: []string{"automation_reply_outbox"},
		Keep: "no independent term, to prevent duplicate sends after a rule is recreated", OwnerDeletes: "the receipt and request fingerprint survive a personal rule deletion, without message text. Removing the owner or the space of the linked rule or run removes them"},
	{Name: "automations", Owner: OwnerHub, Tables: []string{"automation_rules", "automation_runs", "automation_timers", "automation_operators"},
		Keep: "no term; a timer lives until it fires or its stop event comes", OwnerDeletes: "deleting a rule deletes its runs and timers"},
	{Name: "designs", Owner: OwnerHub,
		Tables: []string{"design_projects", "design_members", "design_team_grants", "design_invites", "design_invite_acceptances", "design_requests",
			"design_share_links", "design_static_pages", "design_private_snapshots", "design_private_snapshot_pages", "design_share_views", "design_guest_comments", "design_access_log", "design_copies"},
		Keep:         "no term",
		OwnerDeletes: "the project's row (title, kind, preview, kit, team, working-copy machine) is the hub's; a machine that is off does not take it from the library, only deleting the project or taking the access away in the hub does"},
	{Name: "access to documents and resources", Owner: OwnerHub,
		Tables: []string{"resource_access", "resource_access_people", "resource_access_teams", "resource_access_requests",
			"resource_access_log", "resource_guest_links", "resource_guest_comments"},
		Keep: "no term", OwnerDeletes: "taking an access away deletes its row; the log stays"},
	{Name: "documents' comments", Owner: OwnerHub,
		Tables: []string{"doc_meta", "doc_threads", "doc_comments", "doc_comment_mentions", "doc_reads", "board_bindings"},
		Keep:   "no term", OwnerDeletes: "nothing removes them"},
	{Name: "sites", Owner: OwnerHub,
		Tables: []string{"sites", "site_deployments", "site_blobs", "site_space_blobs", "site_pending", "site_tokens"},
		Keep:   "no term; an upload in flight until it is committed or expires", OwnerDeletes: "nothing removes a site's rows by age"},
	{Name: "password safe", Owner: OwnerHub, Tables: []string{"vault_entries", "vault_grants", "vault_audit"},
		Keep: "no term", OwnerDeletes: "deleting an entry deletes it and its grants; the audit stays"},
	{Name: "passes to machines and sites", Owner: OwnerHub, Tables: []string{"entry_tickets"},
		Keep: "a minute to trade, twelve hours as the note that the person opened the machine, then swept by time", OwnerDeletes: "nothing: a pass names a person and goes by time"},
	{Name: "the installation", Owner: OwnerHub, Tables: []string{"schema_migrations", "rollout_switches", "job_leases", "instance_defaults", "safe_ref_tenants"},
		Keep: "no term", OwnerDeletes: "nothing: they describe the hub itself"},
}
