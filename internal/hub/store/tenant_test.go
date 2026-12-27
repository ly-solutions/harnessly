package store

import (
	"sort"
	"testing"
)

// noSpace lists the tables that carry no space_id, each with what ties its rows to a space instead (or why nothing
// does). A table that is not here must name its space: a new table of people's data either gets a space_id column or
// a line here that says why it needs none.
var noSpace = map[string]string{
	// The installation itself.
	"schema_migrations": "installation", "instance_defaults": "installation", "safe_ref_tenants": "installation: tenants kept by their key, spaces and organizations alike", "automation_operators": "person", "rollout_switches": "installation", "currency_rates": "installation", "prices": "installation", "llm_import_runs": "installation: a one-time move of the old gateway data",
	"eval_arms": "installation: the catalog of the evaluation", "eval_tasks": "installation: the catalog of the evaluation", "eval_suites": "installation: the catalog of the evaluation",
	"auth_challenges": "installation", "auth_events": "installation", "ingest_cursors": "installation", "job_leases": "installation",
	// A person, in whatever space they are.
	"users": "person", "identities": "person", "passkeys": "person", "sessions": "person", "api_tokens": "person: the apps a person connected (client API)", "devices": "person: their desktop apps (HRN-1900)", "device_links": "person: by the device", "admin_notification_reads": "person: opaque read markers only", "notice_items": "person: their notices (HRN-1421)", "notice_settings": "person: their notification switches", "person_settings": "person",
	"dot_watch_items": "person: their proactive agent alarms and cases (HRN-1912)", "dot_item_links": "person: by watch item", "dot_messages": "person: their Dot chat stream", "dot_worker_runs": "person: their hidden Dot worker runs", "dot_provider_holds": "person: background provider cooldowns", "dot_worker_timeouts": "person", "dot_settings": "person: their Dot pause switch",
	"dot_case_entities": "person: by their Dot case",
	"dot_case_state":    "person: by their Dot case (HRN-2045)", "dot_case_members": "person: by their Dot case (HRN-2045)", "dot_case_keys": "person: by their Dot case (HRN-2045)", "dot_case_facts": "person: by their Dot case (HRN-2045)", "dot_case_log": "person: by their Dot case (HRN-2045)", "dot_case_events": "person: by their Dot case (HRN-2045)", "dot_case_marks": "person: by their Dot case (HRN-2045)",
	"dot_replays":           "person: their isolated Dot test runs",
	"dot_rules":             "person: their Dot behaviour rules and preferences",
	"dot_costs":             "person: what their Metis spent, by stage",
	"dot_feedback":          "person: their marks on Metis's cards",
	"prompt_suggestions":    "person: their Tab prompt suggestions, impressions, and outcomes inside this installation",
	"dot_card_tags":         "person: their multi-reaction tags on Metis's cards",
	"dot_user_profiles":     "person: their Living Personality v2 world profile",
	"dot_model_chains":      "person/org/system: model fallback chain policies for Metis",
	"dot_provider_breakers": "global/payer: shared circuit-breaker state per payer and provider",
	"dot_fact_origins":      "person: by their case and fact",
	"dot_memory_review":     "person: review of generated case notes",
	"dot_episodes":          "person: delivery state and ownership of a specific action",
	"dot_decisions":         "person: per-run decision record",
	"dot_run_evidence":      "person: per-run evidence registry for zero-hallucination digests",
	"dot_sources":           "person: the places where their information lives (Metis vNext graph)",
	"dot_edges":             "person: the links between their cases, spheres, places and people (Metis vNext graph)",
	"dot_questions":         "person: Metis's questions to them and their answers",
	"dot_knowledge":         "person: what Metis knows from their answers",
	"dot_thread_chats":      "person: their Dot message or section",
	"env_person_group":      "person", "env_person_off": "person", "env_builtin_person_off": "person: the hub's own items they switched off, in every space", "role_grants": "person",
	"entry_tickets":             "person",
	"bus_event_content":         "event: its row is bus_events by seq, which carries the space; a deleted space takes it with the events",
	"bus_subscriptions":         "person: their subscriptions to the journal; owner '' is the hub's own",
	"bus_triggers":              "person: their catalog of triggers (HRN-1727)",
	"bus_event_types":           "person: the kinds of events their own systems send by API (HRN-1818)",
	"bus_emit_limits":           "person: the rate of their emit tokens (HRN-1818)",
	"bus_seq":                   "installation: the one counter of the journal",
	"dot_expectations":          "person: by Dot watch item",
	"dot_expectation_events":    "person: by Dot watch item",
	"dot_expectation_versions":  "person: by Dot watch item",
	"dot_watchers":              "person: by Dot watch item",
	"dot_watcher_firings":       "person: by Dot watch item",
	"dot_connection_cards":      "person: the cards of their connections",
	"dot_watcher_effects":       "person: the journal of their watchers' effects",
	"dot_routines":              "person: by Dot watch item and compatibility rule",
	"dot_scout_sources":         "connection: the polls Dot enabled for it",
	"connection_tools":          "connection: its catalog of tools (HRN-1822)",
	"connection_calls":          "connection: the journal of calls through its holder (HRN-1822)",
	"connection_oauth":          "connection: its OAuth client, tokens and refresh lease (HRN-1822)",
	"connection_oauth_flows":    "connection: a sign-in waiting for its callback",
	"trigger_template_versions": "trigger template: a template's (HRN-1819)",
	"trigger_rollouts":          "trigger template: a template's, per member",
	// The connections the hub keeps: the connection's row names its space.
	"sources": "connection", "source_versions": "connection: a source's", "source_state": "connection: a source's", "connection_bindings": "connection",
	"executor_beats": "machine",
	"hook_spool":     "connection: a source's webhook bodies (HRN-1822)", "hook_seen": "connection: a source's deliveries", "hook_aliases": "connection: a source's old addresses",
	// An organization, or a child of a row that names its space.
	"orgs": "organization", "org_changes": "organization", "org_features": "organization", "org_signals": "organization",
	"team_members": "team", "invite_team": "invite", "invite_uses": "invite", "limit_rules": "scope",
	"catalog_items": "organization", "env_entries": "scope", "env_groups": "scope", "env_presets": "scope", "env_apply_pending": "scope",
	// A machine, whose row names the space.
	"desktop_requests":      "machine: the requesting chat runs on a machine of the space",
	"design_agent_comments": "machine", "machine_access": "machine", "machine_debug_openings": "machine", "machine_budgets": "machine", "machine_cards": "machine", "machine_projects": "machine", "machine_env": "machine",
	"machine_builders": "machine", "machine_hw": "machine", "machine_links": "machine", "machine_managed": "machine", "machine_metrics_5m": "machine", "machine_provider_limits": "machine",
	"machine_ops": "machine", "machine_resources": "machine", "machine_resource_conflicts": "machine", "machine_trust": "machine", "agent_connections": "machine",
	"migration_objects": "machine", "migration_runs": "machine", "env_state": "machine", "offline_chats": "machine",
	"offline_prompts": "machine", "history_conversations": "machine", "chat_work": "machine", "history_cursors": "machine", "history_entries": "machine",
	"history_sidebars": "machine", "review_notes": "machine", "history_turns": "machine", "memory_notes": "machine", "voice_takes": "machine", "db_blobs": "machine or person: by the chat or the recording it belongs to",
	"upload_owners": "machine", "upload_refs": "machine", "agent_session_mrs": "machine", "session_facts": "machine", "merged_mrs": "machine",
	"usage_calls": "machine", "usage_session_sums": "machine", "eff_pulse": "machine", "eff_regression_alerts": "machine", "eff_source_facts": "machine", "eff_source_state": "machine",
	"env_proposals": "machine", "tbot_joins": "machine", "automation_rules": "machine", "automation_runs": "machine", "automation_timers": "machine", "eval_schedules": "machine", "eval_batches": "machine", "eval_runs": "machine", "eval_checks": "machine", "usage_quarantine": "machine",
	"automation_reply_consents": "person, by automation rule and its machine",
	"automation_reply_outbox":   "person, with references to an automation rule and run while they exist",
	// A design, which is a project of a machine.
	"design_access_log": "design", "design_guest_comments": "design", "design_invites": "design", "design_invite_acceptances": "design", "design_members": "design",
	"design_projects": "design", "design_requests": "design", "design_share_links": "design", "design_share_views": "design",
	"design_team_grants": "design", "design_private_snapshots": "design", "design_private_snapshot_pages": "design",
	"design_static_pages": "design share link → machine → space",
	// A provider account and what is read from it.
	"accounts": "account", "account_balances": "account", "account_grants": "account", "account_window_cycles": "account",
	"account_windows": "account",
	// A site carries the slug of its space.
	"sites": "site", "site_blobs": "site", "site_deployments": "site", "site_pending": "site", "site_space_blobs": "site", "site_tokens": "site",
	// The vault has scopes of its own.
	"vault_audit": "vault", "vault_entries": "vault", "vault_grants": "vault",
	// Reached only through a document, after the check on the document.
	"doc_threads": "document", "doc_comments": "document", "doc_reads": "document", "doc_comment_mentions": "document",
	// Reached only through a guest link, which names its space.
	"resource_guest_comments": "guest link",
}

func TestTablesNameTheirSpace(t *testing.T) {
	for _, driver := range []Driver{SQLite, Postgres} {
		s, err := ExpectedSchema(driver)
		if err != nil {
			t.Fatal(err)
		}
		var missing, stale []string
		for name, tbl := range s.Tables {
			has := name == "spaces"
			for _, c := range tbl.Columns {
				if c.Name == "space_id" {
					has = true
				}
			}
			_, listed := noSpace[name]
			switch {
			case !has && !listed:
				missing = append(missing, name)
			case has && listed:
				stale = append(stale, name)
			}
		}
		sort.Strings(missing)
		sort.Strings(stale)
		if len(missing) > 0 {
			t.Errorf("%s: tables without space_id: %v. Give the table a space_id, or list it in noSpace with what ties its rows to a space", driver, missing)
		}
		if len(stale) > 0 {
			t.Errorf("%s: tables listed in noSpace that have a space_id now: %v", driver, stale)
		}
	}
	for _, name := range []string{"doc_meta", "resource_access", "resource_access_people", "resource_access_teams",
		"resource_access_requests", "resource_access_log", "resource_guest_links"} {
		if _, ok := noSpace[name]; ok {
			t.Errorf("%s holds documents or rights: it must name its space", name)
		}
	}
}
