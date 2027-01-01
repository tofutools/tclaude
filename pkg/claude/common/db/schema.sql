CREATE TABLE schema_version (version INTEGER NOT NULL);

CREATE TABLE group_template_agents (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			template_id     INTEGER NOT NULL
			                  REFERENCES group_templates(id) ON DELETE CASCADE,
			ordinal         INTEGER NOT NULL DEFAULT 0,
			name            TEXT NOT NULL,
			role            TEXT NOT NULL DEFAULT '',
			descr           TEXT NOT NULL DEFAULT '',
			initial_message TEXT NOT NULL DEFAULT '',
			is_owner        INTEGER NOT NULL DEFAULT 0,
			permissions     TEXT NOT NULL DEFAULT '[]'
		, spawn_profile TEXT NOT NULL DEFAULT '', harness TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '', effort TEXT NOT NULL DEFAULT '', sandbox TEXT NOT NULL DEFAULT '', approval TEXT NOT NULL DEFAULT '', role_ref TEXT NOT NULL DEFAULT '', wave INTEGER NOT NULL DEFAULT 0, profile_inline TEXT NOT NULL DEFAULT '', spawn_profile_id INTEGER);

CREATE INDEX idx_group_template_agents_template
			ON group_template_agents(template_id);

CREATE INDEX idx_template_agents_spawn_profile_id ON group_template_agents(spawn_profile_id);

CREATE TRIGGER stable_ref_template_agent_profile_insert
			AFTER INSERT ON group_template_agents BEGIN
				UPDATE group_template_agents SET spawn_profile_id = COALESCE(NEW.spawn_profile_id,
					(SELECT id FROM spawn_profiles WHERE name = NEW.spawn_profile))
				 WHERE id = NEW.id;
			END;

CREATE TRIGGER stable_ref_template_agent_profile_update
			AFTER UPDATE OF spawn_profile ON group_template_agents
			WHEN NEW.spawn_profile IS NOT OLD.spawn_profile BEGIN
				UPDATE group_template_agents SET spawn_profile_id = CASE
					WHEN NEW.spawn_profile_id IS NOT OLD.spawn_profile_id THEN NEW.spawn_profile_id
					ELSE (SELECT id FROM spawn_profiles WHERE name = NEW.spawn_profile) END
				 WHERE id = NEW.id;
			END;

CREATE TABLE agent_tags (
			agent_id TEXT NOT NULL REFERENCES agents(agent_id) ON DELETE CASCADE,
			tag      TEXT NOT NULL,
			PRIMARY KEY (agent_id, tag)
		);

CREATE INDEX idx_agent_tags_tag ON agent_tags(tag);

CREATE TABLE sandbox_profile_global_assignment (
			id           INTEGER PRIMARY KEY CHECK (id = 1),
			profile_name TEXT NOT NULL,
			profile_id   INTEGER NOT NULL REFERENCES sandbox_profiles(id) ON DELETE CASCADE
		);

CREATE TABLE spawn_profile_aliases (
			alias TEXT PRIMARY KEY,
			profile_id INTEGER NOT NULL REFERENCES spawn_profiles(id) ON DELETE CASCADE
		);

CREATE INDEX idx_spawn_profile_aliases_profile
			ON spawn_profile_aliases(profile_id);

CREATE TRIGGER spawn_profile_alias_not_name_insert
		BEFORE INSERT ON spawn_profile_aliases
		WHEN EXISTS (SELECT 1 FROM spawn_profiles WHERE name = NEW.alias)
		BEGIN
			SELECT RAISE(ABORT, 'spawn profile handle already exists');
		END;

CREATE TRIGGER spawn_profile_alias_not_name_update
		BEFORE UPDATE OF alias ON spawn_profile_aliases
		WHEN EXISTS (SELECT 1 FROM spawn_profiles WHERE name = NEW.alias)
		BEGIN
			SELECT RAISE(ABORT, 'spawn profile handle already exists');
		END;

CREATE TABLE agent_message_attachments (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			message_id INTEGER NOT NULL REFERENCES agent_messages(id) ON DELETE CASCADE,
			ordinal INTEGER NOT NULL,
			filename TEXT NOT NULL,
			content_type TEXT NOT NULL DEFAULT 'application/octet-stream',
			size_bytes INTEGER NOT NULL,
			storage_path TEXT NOT NULL,
			UNIQUE(message_id, ordinal)
		);

CREATE INDEX idx_agent_message_attachments_message ON agent_message_attachments(message_id, ordinal);

CREATE TABLE operator_agent_messages (
			message_id INTEGER PRIMARY KEY REFERENCES agent_messages(id) ON DELETE CASCADE
		);

CREATE TABLE process_snippet_library (
			id         INTEGER PRIMARY KEY CHECK(id = 1),
			generation INTEGER NOT NULL CHECK(generation >= 0)
		);

CREATE TABLE agent_standing_order_messages (
			message_id     INTEGER PRIMARY KEY
			               REFERENCES agent_messages(id) ON DELETE CASCADE,
			order_id       INTEGER NOT NULL,
			order_revision INTEGER NOT NULL,
			opencode_message_id TEXT NOT NULL UNIQUE
		);

CREATE TABLE agent_standing_order_hook_selectors (
			order_id INTEGER NOT NULL
			         REFERENCES agent_standing_orders(id) ON DELETE CASCADE,
			harness  TEXT NOT NULL,
			event    TEXT NOT NULL,
			PRIMARY KEY (order_id, harness, event)
		);

CREATE INDEX idx_agent_standing_order_hook_selectors_event
			ON agent_standing_order_hook_selectors(harness, event, order_id);

CREATE TABLE "sessions" (
			id              TEXT PRIMARY KEY,
			tmux_session    TEXT NOT NULL DEFAULT '',
			pid             INTEGER NOT NULL DEFAULT 0,
			cwd             TEXT NOT NULL DEFAULT '',
			conv_id         TEXT NOT NULL DEFAULT '',
			status          TEXT NOT NULL DEFAULT 'idle',
			status_detail   TEXT NOT NULL DEFAULT '',
			auto_registered INTEGER NOT NULL DEFAULT 0,
			created_at      INTEGER NOT NULL,
			updated_at      INTEGER NOT NULL
		, context_pct REAL NOT NULL DEFAULT 0, subagent_count INTEGER NOT NULL DEFAULT 0, last_hook INTEGER, tokens_input INTEGER NOT NULL DEFAULT 0, tokens_output INTEGER NOT NULL DEFAULT 0, context_window_size INTEGER NOT NULL DEFAULT 0, nudged_pct REAL NOT NULL DEFAULT 0, exit_reason TEXT, model TEXT NOT NULL DEFAULT '', effort_level TEXT NOT NULL DEFAULT '', pending_conv TEXT NOT NULL DEFAULT '', cost_usd REAL NOT NULL DEFAULT 0, model_id TEXT NOT NULL DEFAULT '', harness TEXT NOT NULL DEFAULT 'claude', sandbox_mode TEXT NOT NULL DEFAULT '', remote_control INTEGER NOT NULL DEFAULT 0, virtual_cost_usd REAL NOT NULL DEFAULT 0, agent_id TEXT NOT NULL DEFAULT '', last_statusline_json TEXT NOT NULL DEFAULT '', subagents_json TEXT NOT NULL DEFAULT '', ask_user_question_timeout TEXT NOT NULL DEFAULT '', effective_sandbox_config TEXT NOT NULL DEFAULT '', approval_policy TEXT NOT NULL DEFAULT '', approval_auto_review INTEGER NOT NULL DEFAULT 0, resume_provenance TEXT NOT NULL DEFAULT '', exit_intent TEXT NOT NULL DEFAULT '', exit_intent_event_id TEXT NOT NULL DEFAULT '', exit_intent_generation TEXT NOT NULL DEFAULT '', exit_intent_at INTEGER, exit_callback_generation TEXT NOT NULL DEFAULT '', exit_callback_token_hash TEXT NOT NULL DEFAULT '', exit_callback_pane_id TEXT NOT NULL DEFAULT '', exit_callback_used_at INTEGER, exit_launch_gate_state TEXT NOT NULL DEFAULT '', auto_memory INTEGER NOT NULL DEFAULT 0, bg_shells_json TEXT NOT NULL DEFAULT '', context_features TEXT NOT NULL DEFAULT '', auto_compact_window TEXT NOT NULL DEFAULT '', os_sandbox_state TEXT NOT NULL DEFAULT '', os_sandbox_source TEXT NOT NULL DEFAULT '', os_sandbox_unverified INTEGER NOT NULL DEFAULT 0, sandbox_mode_source TEXT NOT NULL DEFAULT '', sandbox_implementation TEXT NOT NULL DEFAULT 'harness-builtin', monitors_json TEXT NOT NULL DEFAULT '', peer_messaging INTEGER NOT NULL DEFAULT 0, rc_session_url TEXT NOT NULL DEFAULT '', rc_session_url_at INTEGER NOT NULL DEFAULT 0, forks_json TEXT NOT NULL DEFAULT '', awaiting_since INTEGER, heard_at INTEGER, turn_at INTEGER) STRICT;

CREATE INDEX idx_sessions_conv_id ON sessions(conv_id);

CREATE INDEX idx_sessions_status_updated ON sessions(status, updated_at);

CREATE TRIGGER sessions_awaiting_since AFTER UPDATE OF status ON sessions
			WHEN (NEW.status IN ('awaiting_permission', 'awaiting_input')) <> (OLD.status IN ('awaiting_permission', 'awaiting_input')) BEGIN
				UPDATE sessions SET awaiting_since = CASE WHEN NEW.status IN ('awaiting_permission', 'awaiting_input')
					THEN CAST(unixepoch('subsec') * 1000 AS INTEGER) * 1000000 END
				WHERE id = NEW.id;
			END;

CREATE TABLE "notify_state" (
			session_id  TEXT PRIMARY KEY,
			notified_at INTEGER NOT NULL
		) STRICT;

CREATE TABLE "usage_cache" (
			id              INTEGER PRIMARY KEY,
			data            TEXT NOT NULL DEFAULT '{}',
			fetched_at      INTEGER,
			last_attempt_at INTEGER
		) STRICT;

CREATE TABLE "git_cache" (
			repo_hash  TEXT PRIMARY KEY,
			data       TEXT NOT NULL DEFAULT '{}',
			fetched_at INTEGER
		) STRICT;

CREATE TABLE "conv_index" (
			conv_id       TEXT PRIMARY KEY,
			project_dir   TEXT NOT NULL,
			full_path     TEXT NOT NULL,
			file_mtime    INTEGER,
			file_size     INTEGER NOT NULL DEFAULT 0,
			first_prompt  TEXT NOT NULL DEFAULT '',
			summary       TEXT NOT NULL DEFAULT '',
			custom_title  TEXT NOT NULL DEFAULT '',
			message_count INTEGER NOT NULL DEFAULT 0,
			created       INTEGER,
			modified      INTEGER,
			git_branch    TEXT NOT NULL DEFAULT '',
			project_path  TEXT NOT NULL DEFAULT '',
			is_sidechain  INTEGER NOT NULL DEFAULT 0,
			indexed_at    INTEGER
		, archived_at INTEGER, git_branch_startup TEXT NOT NULL DEFAULT '', harness TEXT NOT NULL DEFAULT 'claude') STRICT;

CREATE INDEX idx_conv_index_project_dir ON conv_index(project_dir);

CREATE INDEX idx_conv_index_archived
			ON conv_index(archived_at);

CREATE TABLE "conv_embeddings" (
			conv_id     TEXT NOT NULL,
			chunk_index INTEGER NOT NULL,
			chunk_type  TEXT NOT NULL DEFAULT 'content',
			chunk_text  TEXT NOT NULL DEFAULT '',
			embedding   BLOB NOT NULL,
			model       TEXT NOT NULL DEFAULT '',
			created_at  INTEGER,
			PRIMARY KEY (conv_id, chunk_index)
		) STRICT;

CREATE INDEX idx_conv_embeddings_conv_id ON conv_embeddings(conv_id);

CREATE TABLE "agent_groups" (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			name        TEXT NOT NULL UNIQUE,
			descr       TEXT NOT NULL DEFAULT '',
			created_at  INTEGER NOT NULL
		, archived_at INTEGER, default_cwd TEXT NOT NULL DEFAULT '', default_context TEXT NOT NULL DEFAULT '', max_members INTEGER NOT NULL DEFAULT 0, notify_enabled INTEGER NOT NULL DEFAULT 1, default_profile TEXT NOT NULL DEFAULT '', remote_control INTEGER, mission TEXT NOT NULL DEFAULT '', source_template TEXT NOT NULL DEFAULT '', parent_id INTEGER REFERENCES agent_groups(id) ON DELETE SET NULL, default_profile_id INTEGER, source_template_id INTEGER, sandbox_profile TEXT NOT NULL DEFAULT '', sandbox_profile_id INTEGER, attachment_url TEXT NOT NULL DEFAULT '', attachment_label TEXT NOT NULL DEFAULT '', route_generation INTEGER NOT NULL DEFAULT 0, owner_scopes_json TEXT NOT NULL DEFAULT ''
			CHECK(length(CAST(owner_scopes_json AS BLOB)) BETWEEN 0 AND 262144), default_spawn_group INTEGER NOT NULL DEFAULT 0, environment_json TEXT NOT NULL DEFAULT '[]', reinject_after_compact TEXT NOT NULL DEFAULT '', default_prompts TEXT NOT NULL DEFAULT '[]', mission_header TEXT NOT NULL DEFAULT '', chat_start_channel TEXT NOT NULL DEFAULT '') STRICT;

CREATE INDEX idx_agent_groups_archived
			ON agent_groups(archived_at);

CREATE INDEX idx_agent_groups_default_profile_id ON agent_groups(default_profile_id);

CREATE INDEX idx_agent_groups_source_template_id ON agent_groups(source_template_id);

CREATE INDEX idx_agent_groups_sandbox_profile_id ON agent_groups(sandbox_profile_id);

CREATE TRIGGER stable_ref_group_profile_insert
			AFTER INSERT ON agent_groups BEGIN
				UPDATE agent_groups SET default_profile_id = COALESCE(NEW.default_profile_id,
					(SELECT id FROM spawn_profiles WHERE name = NEW.default_profile))
				 WHERE id = NEW.id;
			END;

CREATE TRIGGER stable_ref_group_profile_update
			AFTER UPDATE OF default_profile ON agent_groups
			WHEN NEW.default_profile IS NOT OLD.default_profile BEGIN
				UPDATE agent_groups SET default_profile_id = CASE
					WHEN NEW.default_profile_id IS NOT OLD.default_profile_id THEN NEW.default_profile_id
					ELSE (SELECT id FROM spawn_profiles WHERE name = NEW.default_profile) END
				 WHERE id = NEW.id;
			END;

CREATE TRIGGER stable_ref_group_template_insert
			AFTER INSERT ON agent_groups BEGIN
				UPDATE agent_groups SET source_template_id = COALESCE(NEW.source_template_id,
					(SELECT id FROM group_templates WHERE name = NEW.source_template))
				 WHERE id = NEW.id;
			END;

CREATE TRIGGER stable_ref_group_template_update
			AFTER UPDATE OF source_template ON agent_groups
			WHEN NEW.source_template IS NOT OLD.source_template BEGIN
				UPDATE agent_groups SET source_template_id = CASE
					WHEN NEW.source_template_id IS NOT OLD.source_template_id THEN NEW.source_template_id
					ELSE (SELECT id FROM group_templates WHERE name = NEW.source_template) END
				 WHERE id = NEW.id;
			END;

CREATE TRIGGER sandbox_profile_group_ref_insert
			BEFORE INSERT ON agent_groups
			WHEN NEW.sandbox_profile_id IS NOT NULL
			 AND NOT EXISTS (SELECT 1 FROM sandbox_profiles WHERE id = NEW.sandbox_profile_id)
			BEGIN SELECT RAISE(ABORT, 'sandbox profile reference does not exist'); END;

CREATE TRIGGER sandbox_profile_group_ref_update
			BEFORE UPDATE OF sandbox_profile_id ON agent_groups
			WHEN NEW.sandbox_profile_id IS NOT NULL
			 AND NOT EXISTS (SELECT 1 FROM sandbox_profiles WHERE id = NEW.sandbox_profile_id)
			BEGIN SELECT RAISE(ABORT, 'sandbox profile reference does not exist'); END;

CREATE UNIQUE INDEX idx_agent_groups_one_default_spawn
			ON agent_groups(default_spawn_group) WHERE default_spawn_group = 1;

CREATE TRIGGER agent_groups_federation_identity AFTER INSERT ON agent_groups
 BEGIN INSERT INTO federation_group_identities(group_id,opaque_id) VALUES(NEW.id,'grp_'||lower(hex(randomblob(16)))); END;

CREATE TRIGGER usage_profile_assignments_group_gone
			AFTER DELETE ON agent_groups BEGIN
				DELETE FROM usage_profile_assignments
				WHERE scope = 'group' AND scope_id = CAST(OLD.id AS TEXT);
			END;

CREATE TRIGGER chat_channels_group_changed AFTER UPDATE OF name, archived_at ON agent_groups
WHEN OLD.name <> NEW.name OR (OLD.archived_at IS NULL) <> (NEW.archived_at IS NULL)
BEGIN
	UPDATE chat_channels SET version = version + 1 WHERE group_id = NEW.id;
END;

CREATE TABLE "agent_cron_jobs" (
			id               INTEGER PRIMARY KEY AUTOINCREMENT,
			name             TEXT NOT NULL DEFAULT '',
			owner_agent       TEXT NOT NULL,
			target_agent      TEXT NOT NULL,
			group_id         INTEGER NOT NULL DEFAULT 0,
			interval_seconds INTEGER NOT NULL,
			subject          TEXT NOT NULL DEFAULT '',
			body             TEXT NOT NULL DEFAULT '',
			enabled          INTEGER NOT NULL DEFAULT 1,
			created_at       INTEGER NOT NULL,
			last_run_at      INTEGER,
			last_run_status  TEXT NOT NULL DEFAULT ''
		, target_kind TEXT NOT NULL DEFAULT 'conv'
			CHECK (target_kind IN ('conv', 'group')), cron_expr TEXT NOT NULL DEFAULT '', target_role TEXT NOT NULL DEFAULT '', disabled_reason TEXT NOT NULL DEFAULT '', run_immediately INTEGER NOT NULL DEFAULT 0, queue_when_offline INTEGER NOT NULL DEFAULT 0, operator_authored INTEGER NOT NULL DEFAULT 0, action_kind TEXT NOT NULL DEFAULT 'message' CHECK (action_kind IN ('message','spawn')), spawn_profile TEXT NOT NULL DEFAULT '', spawn_role_refs_json TEXT NOT NULL DEFAULT '[]', spawn_name_template TEXT NOT NULL DEFAULT '', spawn_instruction_template TEXT NOT NULL DEFAULT '', spawn_concurrency_policy TEXT NOT NULL DEFAULT 'Forbid' CHECK (spawn_concurrency_policy IN ('Forbid','Replace','Allow')), spawn_max_live_workers INTEGER NOT NULL DEFAULT 1 CHECK (spawn_max_live_workers > 0), spawn_worker_deadline_seconds INTEGER NOT NULL DEFAULT 0 CHECK (spawn_worker_deadline_seconds >= 0), owner_peer TEXT NOT NULL DEFAULT '', owner_peer_agent TEXT NOT NULL DEFAULT '', body_wheel_id TEXT NOT NULL DEFAULT '', made_by_peer TEXT NOT NULL DEFAULT '', made_by_act TEXT NOT NULL DEFAULT '') STRICT;

CREATE INDEX idx_agent_cron_jobs_owner ON agent_cron_jobs(owner_agent);

CREATE INDEX idx_agent_cron_jobs_target ON agent_cron_jobs(target_agent);

CREATE INDEX idx_agent_cron_jobs_owner_peer ON agent_cron_jobs(owner_peer) WHERE owner_peer <> '';

CREATE TABLE "agent_cron_runs" (
			id        INTEGER PRIMARY KEY AUTOINCREMENT,
			job_id    INTEGER NOT NULL REFERENCES agent_cron_jobs(id) ON DELETE CASCADE,
			fired_at  INTEGER NOT NULL,
			status    TEXT NOT NULL DEFAULT '',
			error_msg TEXT NOT NULL DEFAULT ''
		, worker_id INTEGER, worker_agent TEXT NOT NULL DEFAULT '') STRICT;

CREATE INDEX idx_agent_cron_runs_job
			ON agent_cron_runs(job_id, fired_at DESC);

CREATE TABLE "agent_conv_succession" (
			old_conv_id   TEXT PRIMARY KEY,
			new_conv_id   TEXT NOT NULL,
			reason        TEXT NOT NULL DEFAULT '',
			succeeded_at  INTEGER NOT NULL
		, agent_id TEXT NOT NULL DEFAULT '') STRICT;

CREATE INDEX idx_agent_conv_succession_new
			ON agent_conv_succession(new_conv_id);

CREATE TABLE "agent_clone_history" (
			source_agent_id TEXT NOT NULL,
			cloned_at      INTEGER NOT NULL
		) STRICT;

CREATE INDEX idx_clone_history_source
			ON agent_clone_history(source_agent_id, cloned_at);

CREATE TABLE "agent_group_audit" (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			group_id   INTEGER NOT NULL REFERENCES agent_groups(id) ON DELETE CASCADE,
			old_name   TEXT NOT NULL,
			new_name   TEXT NOT NULL,
			by_conv    TEXT NOT NULL DEFAULT '',
			at         INTEGER NOT NULL
		, by_agent TEXT NOT NULL DEFAULT '') STRICT;

CREATE INDEX idx_agent_group_audit_group
			ON agent_group_audit(group_id, at);

CREATE TABLE "agent_head_aliases" (
			handle         TEXT PRIMARY KEY,
			anchor_conv_id TEXT NOT NULL,
			created_at     INTEGER NOT NULL,
			by_conv        TEXT NOT NULL DEFAULT ''
		, by_agent TEXT NOT NULL DEFAULT '', anchor_agent_id TEXT NOT NULL DEFAULT '') STRICT;

CREATE INDEX idx_agent_head_aliases_anchor
			ON agent_head_aliases(anchor_conv_id);

CREATE TABLE "agent_group_links" (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			from_group_id   INTEGER NOT NULL REFERENCES agent_groups(id) ON DELETE CASCADE,
			to_group_id     INTEGER NOT NULL REFERENCES agent_groups(id) ON DELETE CASCADE,
			mode            TEXT    NOT NULL,
			created_at      INTEGER    NOT NULL,
			by_conv         TEXT    NOT NULL DEFAULT '', by_agent TEXT NOT NULL DEFAULT '', channels INTEGER NOT NULL DEFAULT 1 CHECK(channels IN (0, 1)),
			UNIQUE (from_group_id, to_group_id, mode)
		) STRICT;

CREATE INDEX idx_agent_group_links_from
			ON agent_group_links(from_group_id);

CREATE INDEX idx_agent_group_links_to
			ON agent_group_links(to_group_id);

CREATE TABLE "agent_workdir" (
			conv_id    TEXT PRIMARY KEY,
			dir        TEXT NOT NULL,
			updated_at INTEGER NOT NULL
		, worktree_root TEXT NOT NULL DEFAULT '', branch        TEXT NOT NULL DEFAULT '', agent_id TEXT NOT NULL DEFAULT '') STRICT;

CREATE TABLE "agent_spawn_history" (
			spawner_agent_id TEXT NOT NULL,
			spawned_at      INTEGER NOT NULL
		) STRICT;

CREATE INDEX idx_spawn_history_spawner
			ON agent_spawn_history(spawner_agent_id, spawned_at);

CREATE TABLE "agent_messages" (
			id               INTEGER PRIMARY KEY AUTOINCREMENT,
			group_id         INTEGER NOT NULL DEFAULT 0,
			from_conv        TEXT NOT NULL,
			to_conv          TEXT NOT NULL,
			subject          TEXT NOT NULL DEFAULT '',
			body             TEXT NOT NULL DEFAULT '',
			created_at       INTEGER NOT NULL,
			delivered_at     INTEGER,
			read_at          INTEGER,
			parent_id        INTEGER NOT NULL DEFAULT 0,
			to_recipients    TEXT NOT NULL DEFAULT '',
			cc_recipients    TEXT NOT NULL DEFAULT '',
			original_to_conv TEXT NOT NULL DEFAULT ''
		, from_agent TEXT NOT NULL DEFAULT '', to_agent TEXT NOT NULL DEFAULT '', to_recipient_agents TEXT NOT NULL DEFAULT '', cc_recipient_agents TEXT NOT NULL DEFAULT '', pin_gen INTEGER NOT NULL DEFAULT 0, nudge_claimed_at INTEGER, nudge_attempted_at INTEGER, nudge_attempts INTEGER NOT NULL DEFAULT 0, nudge_cancelled_at INTEGER, nudge_cancel_reason TEXT NOT NULL DEFAULT '', regular_send INTEGER NOT NULL DEFAULT 0, started_at INTEGER, processed_at INTEGER, nudge_discarded_at INTEGER, chat_post_id TEXT NOT NULL DEFAULT '', chat_wake INTEGER NOT NULL DEFAULT 0) STRICT;

CREATE INDEX idx_agent_messages_parent
			ON agent_messages(parent_id);

CREATE INDEX idx_agent_messages_to_agent ON agent_messages(to_agent);

CREATE INDEX idx_agent_messages_regular_agent_backlog
			ON agent_messages(to_agent, regular_send, processed_at) WHERE pin_gen = 0;

CREATE INDEX idx_agent_messages_regular_conv_backlog
			ON agent_messages(to_conv, regular_send, processed_at);

CREATE INDEX idx_agent_messages_group ON agent_messages(group_id);

CREATE INDEX idx_agent_messages_handoff ON agent_messages(id) WHERE subject = 'reincarnation handoff';

CREATE TRIGGER agent_messages_fts_ai AFTER INSERT ON agent_messages BEGIN
	INSERT INTO agent_messages_fts(rowid, subject, body) VALUES (new.id, new.subject, new.body);
END;

CREATE TRIGGER agent_messages_fts_ad AFTER DELETE ON agent_messages BEGIN
	INSERT INTO agent_messages_fts(agent_messages_fts, rowid, subject, body)
		VALUES ('delete', old.id, old.subject, old.body);
END;

CREATE TRIGGER agent_messages_fts_au AFTER UPDATE OF subject, body ON agent_messages BEGIN
	INSERT INTO agent_messages_fts(agent_messages_fts, rowid, subject, body)
		VALUES ('delete', old.id, old.subject, old.body);
	INSERT INTO agent_messages_fts(rowid, subject, body) VALUES (new.id, new.subject, new.body);
END;

CREATE INDEX idx_agent_messages_chat_post ON agent_messages(chat_post_id) WHERE chat_post_id <> '';

CREATE INDEX idx_agent_messages_to_conv_read ON agent_messages(to_conv, created_at, read_at, chat_wake);

CREATE INDEX idx_agent_messages_parties ON agent_messages(from_conv, to_conv, group_id, created_at, chat_wake);

CREATE INDEX idx_agent_messages_undelivered ON agent_messages(to_agent) WHERE delivered_at IS NULL AND read_at IS NULL;

CREATE TRIGGER agent_messages_read_in_chat AFTER UPDATE OF read_at ON agent_messages
WHEN OLD.read_at IS NULL AND NEW.read_at IS NOT NULL AND NEW.chat_post_id <> '' AND NEW.to_agent <> ''
BEGIN
	INSERT INTO chat_read (participant, channel_id, root_id, seq, read_at)
		SELECT NEW.to_agent, b.id, t.root_id, MIN(t.last_seq, b.upto), NEW.read_at FROM (
			SELECT c.id, COALESCE(r.seq, 0) AS mark, COALESCE((SELECT p.seq FROM chat_posts p
				WHERE p.channel_id = c.id AND p.seq > COALESCE(r.seq, 0) AND p.seq <= COALESCE(r.seq, 0) + 50
				AND p.author <> NEW.to_agent AND p.deleted_at IS NULL AND NOT (
				EXISTS (SELECT 1 FROM agent_messages x WHERE x.chat_post_id = p.id AND x.chat_post_id <> '' AND x.to_agent = NEW.to_agent AND x.read_at IS NOT NULL)
				OR EXISTS (SELECT 1 FROM chat_wakes w JOIN agent_messages x ON x.id = w.message_id WHERE w.post_id = p.id AND x.to_agent = NEW.to_agent AND x.read_at IS NOT NULL))
				ORDER BY p.seq LIMIT 1) - 1, MIN(c.last_seq, COALESCE(r.seq, 0) + 50)) AS upto
			FROM chat_posts o CROSS JOIN chat_channels c ON c.id = o.channel_id
			LEFT JOIN chat_read r ON r.participant = NEW.to_agent AND r.channel_id = c.id AND r.root_id = ''
			WHERE o.id = NEW.chat_post_id AND c.kind = 'direct') b
		CROSS JOIN chat_threads t ON t.channel_id = b.id AND t.version > b.mark WHERE b.upto > b.mark AND t.last_seq > 0
		-- The channel's mark may be past answers that were not read (chat history).
		AND NOT EXISTS (SELECT 1 FROM chat_posts p WHERE p.root_id = t.root_id AND p.seq <= b.mark
			AND p.seq > COALESCE((SELECT r.seq FROM chat_read r WHERE r.participant = NEW.to_agent AND r.channel_id = b.id AND r.root_id = t.root_id), 0)
			AND p.author <> NEW.to_agent AND p.deleted_at IS NULL AND NOT (
				EXISTS (SELECT 1 FROM agent_messages x WHERE x.chat_post_id = p.id AND x.chat_post_id <> '' AND x.to_agent = NEW.to_agent AND x.read_at IS NOT NULL)
				OR EXISTS (SELECT 1 FROM chat_wakes w JOIN agent_messages x ON x.id = w.message_id WHERE w.post_id = p.id AND x.to_agent = NEW.to_agent AND x.read_at IS NOT NULL)))
		ON CONFLICT DO UPDATE SET seq = excluded.seq, read_at = excluded.read_at WHERE excluded.seq > seq;
	INSERT INTO chat_read (participant, channel_id, root_id, seq, read_at)
		SELECT NEW.to_agent, b.id, '', b.upto, NEW.read_at FROM (
			SELECT c.id, COALESCE(r.seq, 0) AS mark, COALESCE((SELECT p.seq FROM chat_posts p
				WHERE p.channel_id = c.id AND p.seq > COALESCE(r.seq, 0) AND p.seq <= COALESCE(r.seq, 0) + 50
				AND p.author <> NEW.to_agent AND p.deleted_at IS NULL AND NOT (
				EXISTS (SELECT 1 FROM agent_messages x WHERE x.chat_post_id = p.id AND x.chat_post_id <> '' AND x.to_agent = NEW.to_agent AND x.read_at IS NOT NULL)
				OR EXISTS (SELECT 1 FROM chat_wakes w JOIN agent_messages x ON x.id = w.message_id WHERE w.post_id = p.id AND x.to_agent = NEW.to_agent AND x.read_at IS NOT NULL))
				ORDER BY p.seq LIMIT 1) - 1, MIN(c.last_seq, COALESCE(r.seq, 0) + 50)) AS upto
			FROM chat_posts o CROSS JOIN chat_channels c ON c.id = o.channel_id
			LEFT JOIN chat_read r ON r.participant = NEW.to_agent AND r.channel_id = c.id AND r.root_id = ''
			WHERE o.id = NEW.chat_post_id AND c.kind = 'direct') b
		WHERE b.upto > b.mark
		ON CONFLICT DO UPDATE SET seq = excluded.seq, read_at = excluded.read_at WHERE excluded.seq > seq;
END;

CREATE TABLE "agent_transfer_log" (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			kind           TEXT NOT NULL,
			at             INTEGER NOT NULL,
			format_version INTEGER NOT NULL DEFAULT 0,
			source_group   TEXT NOT NULL DEFAULT '',
			source_home    TEXT NOT NULL DEFAULT '',
			source_os      TEXT NOT NULL DEFAULT '',
			result_group   TEXT NOT NULL DEFAULT '',
			target_dir     TEXT NOT NULL DEFAULT '',
			conv_remaps    TEXT NOT NULL DEFAULT '',
			agent_count    INTEGER NOT NULL DEFAULT 0,
			message_count  INTEGER NOT NULL DEFAULT 0,
			by_conv        TEXT NOT NULL DEFAULT '',
			note           TEXT NOT NULL DEFAULT ''
		, by_agent TEXT NOT NULL DEFAULT '') STRICT;

CREATE INDEX idx_agent_transfer_log_at
			ON agent_transfer_log(at);

CREATE TABLE "group_templates" (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			name            TEXT NOT NULL UNIQUE,
			descr           TEXT NOT NULL DEFAULT '',
			default_context TEXT NOT NULL DEFAULT '',
			created_at      INTEGER NOT NULL,
			updated_at      INTEGER NOT NULL
		, work_pattern TEXT NOT NULL DEFAULT '', process TEXT NOT NULL DEFAULT '', rhythms TEXT NOT NULL DEFAULT '', wave_max_wait INTEGER NOT NULL DEFAULT 0, per_agent_worktrees INTEGER NOT NULL DEFAULT 0, owner_scopes_json TEXT NOT NULL DEFAULT ''
			CHECK(length(CAST(owner_scopes_json AS BLOB)) BETWEEN 0 AND 262144), taskboard TEXT NOT NULL DEFAULT '') STRICT;

CREATE TRIGGER usage_profile_assignments_template_gone
			AFTER DELETE ON group_templates BEGIN
				DELETE FROM usage_profile_assignments
				WHERE scope = 'template' AND scope_id = CAST(OLD.id AS TEXT);
			END;

CREATE TABLE "human_messages" (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			from_conv   TEXT NOT NULL,
			from_title  TEXT NOT NULL DEFAULT '',
			group_name  TEXT NOT NULL DEFAULT '',
			subject     TEXT NOT NULL DEFAULT '',
			body        TEXT NOT NULL,
			created_at  INTEGER NOT NULL,
			read_at     INTEGER
		, from_agent TEXT NOT NULL DEFAULT '', process_run_id TEXT NOT NULL DEFAULT '', process_node_id TEXT NOT NULL DEFAULT '', process_command_id TEXT NOT NULL DEFAULT '', options TEXT NOT NULL DEFAULT '', recommended INTEGER NOT NULL DEFAULT 0, decision TEXT NOT NULL DEFAULT '', decided_at INTEGER, action TEXT NOT NULL DEFAULT '', dismissed_at INTEGER, dismissed_by TEXT NOT NULL DEFAULT '', dismiss_reason TEXT NOT NULL DEFAULT ''
				CHECK(length(CAST(dismiss_reason AS BLOB)) <= 2048), option_attachments TEXT NOT NULL DEFAULT '', file_links TEXT NOT NULL DEFAULT '') STRICT;

CREATE INDEX idx_human_messages_created
			ON human_messages(created_at);

CREATE INDEX idx_human_messages_unread
			ON human_messages(id) WHERE read_at IS NULL;

CREATE INDEX idx_human_messages_undecided
			ON human_messages(id) WHERE options != '' AND decision = '' AND dismissed_at IS NULL;

CREATE TABLE "conv_branch_history" (
			conv_id    TEXT NOT NULL,
			repo_dir   TEXT NOT NULL DEFAULT '',
			branch     TEXT NOT NULL,
			pr_number  INTEGER NOT NULL DEFAULT 0,
			pr_url     TEXT NOT NULL DEFAULT '',
			pr_state   TEXT NOT NULL DEFAULT '',
			source     TEXT NOT NULL DEFAULT 'scan',
			first_seen INTEGER,
			last_seen  INTEGER,
			PRIMARY KEY (conv_id, repo_dir, branch)
		) STRICT;

CREATE TABLE "agent_workspace" (
			conv_id        TEXT PRIMARY KEY,
			cwd            TEXT NOT NULL DEFAULT '',
			branch         TEXT NOT NULL DEFAULT '',
			repo_url       TEXT NOT NULL DEFAULT '',
			default_branch TEXT NOT NULL DEFAULT '',
			pr_number      INTEGER NOT NULL DEFAULT 0,
			pr_url         TEXT NOT NULL DEFAULT '',
			pr_state       TEXT NOT NULL DEFAULT '',
			updated_at     INTEGER
		, agent_id TEXT NOT NULL DEFAULT '') STRICT;

CREATE TABLE "dashboard_prefs" (
			key        TEXT PRIMARY KEY,
			value      TEXT NOT NULL,
			updated_at INTEGER NOT NULL
		) STRICT;

CREATE TRIGGER stable_ref_global_profile_insert
			AFTER INSERT ON dashboard_prefs WHEN NEW.key = 'tclaude.dash.default_profile' BEGIN
				DELETE FROM dashboard_prefs WHERE key = 'tclaude.dash.default_profile_id';
				INSERT INTO dashboard_prefs (key, value, updated_at)
					SELECT 'tclaude.dash.default_profile_id', CAST(id AS TEXT), NEW.updated_at
					  FROM spawn_profiles WHERE name = NEW.value;
			END;

CREATE TRIGGER stable_ref_global_profile_update
			AFTER UPDATE OF value ON dashboard_prefs WHEN NEW.key = 'tclaude.dash.default_profile' BEGIN
				DELETE FROM dashboard_prefs WHERE key = 'tclaude.dash.default_profile_id';
				INSERT INTO dashboard_prefs (key, value, updated_at)
					SELECT 'tclaude.dash.default_profile_id', CAST(id AS TEXT), NEW.updated_at
					  FROM spawn_profiles WHERE name = NEW.value;
			END;

CREATE TRIGGER stable_ref_global_profile_delete
			AFTER DELETE ON dashboard_prefs WHEN OLD.key = 'tclaude.dash.default_profile' BEGIN
				DELETE FROM dashboard_prefs WHERE key = 'tclaude.dash.default_profile_id';
			END;

CREATE TABLE "pending_spawns" (
			label           TEXT PRIMARY KEY,
			group_id        INTEGER NOT NULL,
			role            TEXT NOT NULL DEFAULT '',
			descr           TEXT NOT NULL DEFAULT '',
			name            TEXT NOT NULL DEFAULT '',
			initial_message TEXT NOT NULL DEFAULT '',
			group_context   TEXT NOT NULL DEFAULT '',
			reply_to_conv   TEXT NOT NULL DEFAULT '',
			spawned_by_conv TEXT NOT NULL DEFAULT '',
			worktree_path   TEXT NOT NULL DEFAULT '',
			worktree_branch TEXT NOT NULL DEFAULT '',
			created_at      INTEGER NOT NULL
		, reply_to_agent TEXT NOT NULL DEFAULT '', spawned_by_agent TEXT NOT NULL DEFAULT '', is_owner INTEGER NOT NULL DEFAULT 0, permission_overrides TEXT NOT NULL DEFAULT '', process_command_id TEXT NOT NULL DEFAULT '', effective_sandbox_config TEXT NOT NULL DEFAULT '', agent_id TEXT NOT NULL DEFAULT '', launching INTEGER NOT NULL DEFAULT 0, task_url TEXT NOT NULL DEFAULT '', task_label TEXT NOT NULL DEFAULT '', profile_context TEXT NOT NULL DEFAULT '', codex_app_server INTEGER, codex_app_server_source TEXT NOT NULL DEFAULT '', codex_state_root TEXT NOT NULL DEFAULT '', codex_state_root_source TEXT NOT NULL DEFAULT '', fast_mode_at_launch INTEGER, ssh_workaround INTEGER, capacity_reserved INTEGER NOT NULL DEFAULT 0, briefing TEXT, briefing_in_prompt INTEGER NOT NULL DEFAULT 0, made_by_peer TEXT NOT NULL DEFAULT '') STRICT;

CREATE UNIQUE INDEX idx_pending_spawns_process_command ON pending_spawns(process_command_id) WHERE process_command_id <> '';

CREATE UNIQUE INDEX idx_pending_spawns_agent
			ON pending_spawns(agent_id) WHERE agent_id <> '';

CREATE TABLE "spawn_profiles" (
			id                            INTEGER PRIMARY KEY AUTOINCREMENT,
			name                          TEXT NOT NULL UNIQUE,
			harness                       TEXT NOT NULL DEFAULT '',
			model                         TEXT NOT NULL DEFAULT '',
			effort                        TEXT NOT NULL DEFAULT '',
			sandbox                       TEXT NOT NULL DEFAULT '',
			approval                      TEXT NOT NULL DEFAULT '',
			auto_review                   INTEGER,
			trust_dir                     INTEGER,
			agent_name                    TEXT NOT NULL DEFAULT '',
			role                          TEXT NOT NULL DEFAULT '',
			descr                         TEXT NOT NULL DEFAULT '',
			initial_message               TEXT NOT NULL DEFAULT '',
			sync_worktree                 INTEGER,
			auto_focus                    INTEGER,
			include_group_default_context INTEGER,
			created_at                    INTEGER NOT NULL,
			updated_at                    INTEGER NOT NULL
		, remote_control INTEGER, is_owner INTEGER, permission_overrides TEXT NOT NULL DEFAULT '', ask_user_question_timeout TEXT NOT NULL DEFAULT '', disabled_reason TEXT NOT NULL DEFAULT '', disabled INTEGER NOT NULL DEFAULT 0, auto_memory INTEGER, tools TEXT NOT NULL DEFAULT '', context_features TEXT NOT NULL DEFAULT '', auto_compact_window TEXT NOT NULL DEFAULT '', ssh_workaround INTEGER, sandbox_implementation TEXT NOT NULL DEFAULT '', operator_only INTEGER NOT NULL DEFAULT 0, startup_context TEXT NOT NULL DEFAULT '', context_window_max INTEGER NOT NULL DEFAULT 0, copilot_api INTEGER, fast_mode INTEGER, codex_app_server INTEGER, role_ref TEXT NOT NULL DEFAULT '', role_refs TEXT NOT NULL DEFAULT '[]', fetch_latest_worktree INTEGER, environment_json TEXT NOT NULL DEFAULT '[]', peer_messaging INTEGER, model_proxy TEXT NOT NULL DEFAULT '', prompt_refs TEXT NOT NULL DEFAULT '[]', relaunch_policy TEXT NOT NULL DEFAULT '') STRICT;

CREATE TRIGGER spawn_profile_name_not_alias_insert
		BEFORE INSERT ON spawn_profiles
		WHEN EXISTS (SELECT 1 FROM spawn_profile_aliases WHERE alias = NEW.name)
		BEGIN
			SELECT RAISE(ABORT, 'spawn profile handle already exists');
		END;

CREATE TRIGGER spawn_profile_name_not_alias_update
		BEFORE UPDATE OF name ON spawn_profiles
		WHEN EXISTS (SELECT 1 FROM spawn_profile_aliases WHERE alias = NEW.name)
		BEGIN
			SELECT RAISE(ABORT, 'spawn profile handle already exists');
		END;

CREATE TRIGGER usage_profile_assignments_spawn_profile_gone
			AFTER DELETE ON spawn_profiles BEGIN
				DELETE FROM usage_profile_assignments
				WHERE scope = 'spawn_profile' AND scope_id = CAST(OLD.id AS TEXT);
			END;

CREATE TABLE "ask_threads" (
			term_key   TEXT NOT NULL,
			cwd        TEXT NOT NULL,
			conv_id    TEXT NOT NULL,
			harness    TEXT NOT NULL DEFAULT 'claude',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL, agent_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (term_key, cwd)
		) STRICT;

CREATE TABLE "export_jobs" (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			conv_id       TEXT NOT NULL,
			group_name    TEXT NOT NULL DEFAULT '',
			title         TEXT NOT NULL DEFAULT '',
			instructions  TEXT NOT NULL DEFAULT '',
			preset        TEXT NOT NULL DEFAULT '',
			status        TEXT NOT NULL,
			error         TEXT NOT NULL DEFAULT '',
			artifact_path TEXT NOT NULL DEFAULT '',
			artifact_name TEXT NOT NULL DEFAULT '',
			artifact_size INTEGER NOT NULL DEFAULT 0,
			content_type  TEXT NOT NULL DEFAULT '',
			created_at    INTEGER NOT NULL,
			updated_at    INTEGER NOT NULL
		, worker_conv_id TEXT NOT NULL DEFAULT '', agent_id TEXT NOT NULL DEFAULT '', worker_agent_id TEXT NOT NULL DEFAULT '') STRICT;

CREATE INDEX idx_export_jobs_conv
			ON export_jobs(conv_id);

CREATE TABLE "audit_log" (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			at           INTEGER NOT NULL,
			actor_kind   TEXT NOT NULL DEFAULT '',
			actor_conv   TEXT NOT NULL DEFAULT '',
			actor_label  TEXT NOT NULL DEFAULT '',
			verb         TEXT NOT NULL DEFAULT '',
			target_conv  TEXT NOT NULL DEFAULT '',
			target_label TEXT NOT NULL DEFAULT '',
			group_name   TEXT NOT NULL DEFAULT '',
			detail       TEXT NOT NULL DEFAULT '',
			method       TEXT NOT NULL DEFAULT '',
			path         TEXT NOT NULL DEFAULT '',
			status       INTEGER NOT NULL DEFAULT 0,
			source       TEXT NOT NULL DEFAULT ''
		, actor_agent TEXT NOT NULL DEFAULT '', target_agent TEXT NOT NULL DEFAULT '', event_id TEXT NOT NULL DEFAULT '', related_event_id TEXT NOT NULL DEFAULT '', session_id TEXT NOT NULL DEFAULT '', tmux_session TEXT NOT NULL DEFAULT '', pane_id TEXT NOT NULL DEFAULT '', observer TEXT NOT NULL DEFAULT '', cause_kind TEXT NOT NULL DEFAULT '', observed_process TEXT NOT NULL DEFAULT '', launch_phase TEXT NOT NULL DEFAULT '', exit_code INTEGER, signal TEXT NOT NULL DEFAULT '', lifecycle_action TEXT NOT NULL DEFAULT '', reason TEXT NOT NULL DEFAULT '', observed_state TEXT NOT NULL DEFAULT '', dedup_key TEXT NOT NULL DEFAULT '') STRICT;

CREATE INDEX idx_audit_log_at
			ON audit_log(at);

CREATE UNIQUE INDEX idx_audit_log_exit_dedup
			ON audit_log(dedup_key) WHERE dedup_key <> '';

CREATE INDEX idx_audit_log_event_id
			ON audit_log(event_id) WHERE event_id <> '';

CREATE TABLE "agents" (
			agent_id        TEXT PRIMARY KEY,
			current_conv_id TEXT NOT NULL UNIQUE,
			created_at      INTEGER NOT NULL,
			created_via     TEXT NOT NULL DEFAULT '',
			retired_at      INTEGER,
			retired_by      TEXT NOT NULL DEFAULT '',
			retire_reason   TEXT NOT NULL DEFAULT '',
			pending_name    TEXT NOT NULL DEFAULT ''
		, retired_by_agent TEXT NOT NULL DEFAULT '', initial_spawn_config TEXT NOT NULL DEFAULT '', task_ref_url TEXT NOT NULL DEFAULT '', task_ref_label TEXT NOT NULL DEFAULT '', process_command_id TEXT NOT NULL DEFAULT '', effective_sandbox_config TEXT NOT NULL DEFAULT '', relaunch_profile TEXT NOT NULL DEFAULT '', launch_layers TEXT NOT NULL DEFAULT '') STRICT;

CREATE UNIQUE INDEX idx_agents_process_command ON agents(process_command_id) WHERE process_command_id <> '';

CREATE TRIGGER usage_profile_assignments_agent_gone
			AFTER DELETE ON agents BEGIN
				DELETE FROM usage_profile_assignments
				WHERE scope = 'agent' AND scope_id = OLD.agent_id;
			END;

CREATE TRIGGER external_steward_retired
		AFTER UPDATE OF retired_at ON agents WHEN NEW.retired_at IS NOT NULL BEGIN
			UPDATE external_steward_credentials SET revoked_at = NEW.retired_at
			WHERE agent_id = NEW.agent_id AND revoked_at IS NULL;
		END;

CREATE INDEX idx_agents_active ON agents(agent_id) WHERE retired_at IS NULL;

CREATE TRIGGER collab_drawing_board_sessions_agent_retired
 AFTER UPDATE OF retired_at ON agents WHEN NEW.retired_at IS NOT NULL BEGIN
 DELETE FROM collab_drawing_board_sessions WHERE agent_id = NEW.agent_id;
END;

CREATE TRIGGER group_tasks_unassign_on_retire
		AFTER UPDATE OF retired_at ON agents
		WHEN NEW.retired_at IS NOT NULL AND OLD.retired_at IS NULL
		BEGIN
			INSERT INTO group_task_events (task_id, at, actor, kind, detail)
				SELECT id, NEW.retired_at, 'system:retire', 'unassigned', 'assignee retired'
				FROM group_tasks WHERE assignee_id = NEW.agent_id AND status IN ('open','blocked');
			UPDATE group_tasks SET assignee_id = NULL, assigned_by = '', assigned_at = NULL, updated_at = NEW.retired_at
				WHERE assignee_id = NEW.agent_id AND status IN ('open','blocked');
		END;

CREATE TABLE "agent_conversations" (
			conv_id   TEXT PRIMARY KEY,
			agent_id  TEXT NOT NULL REFERENCES agents(agent_id) ON DELETE CASCADE,
			role      TEXT NOT NULL DEFAULT '',
			reason    TEXT NOT NULL DEFAULT '',
			linked_at INTEGER NOT NULL
		) STRICT;

CREATE INDEX idx_agent_conversations_agent
			ON agent_conversations(agent_id);

CREATE TABLE "agent_group_members" (
				group_id  INTEGER NOT NULL REFERENCES agent_groups(id) ON DELETE CASCADE,
				agent_id  TEXT NOT NULL,
				role      TEXT NOT NULL DEFAULT '',
				descr     TEXT NOT NULL DEFAULT '',
				joined_at INTEGER NOT NULL,
				PRIMARY KEY (group_id, agent_id)
			) STRICT;

CREATE INDEX idx_agent_group_members_agent
				ON agent_group_members(agent_id);

CREATE TRIGGER group_tasks_unassign_on_leave
		AFTER DELETE ON agent_group_members
		BEGIN
			INSERT INTO group_task_events (task_id, at, actor, kind, detail)
				SELECT id, CAST((julianday('now') - 2440587.5) * 86400000000000 AS INTEGER),
					'system:membership', 'unassigned', 'assignee left the group'
				FROM group_tasks
				WHERE group_id = OLD.group_id AND assignee_id = OLD.agent_id AND status IN ('open','blocked');
			UPDATE group_tasks SET assignee_id = NULL, assigned_by = '', assigned_at = NULL,
					updated_at = CAST((julianday('now') - 2440587.5) * 86400000000000 AS INTEGER)
				WHERE group_id = OLD.group_id AND assignee_id = OLD.agent_id AND status IN ('open','blocked');
		END;

CREATE TRIGGER chat_member_joined_group AFTER INSERT ON agent_group_members BEGIN
	UPDATE chat_channels SET version = version + 1, members_version = members_version + 1 WHERE group_id = NEW.group_id;
END;

CREATE TRIGGER chat_member_left_group AFTER DELETE ON agent_group_members BEGIN
	DELETE FROM chat_admins WHERE participant = OLD.agent_id
		AND channel_id IN (SELECT id FROM chat_channels WHERE group_id = OLD.group_id)
		AND NOT EXISTS (SELECT 1 FROM agent_group_owners o WHERE o.group_id = OLD.group_id AND o.agent_id = OLD.agent_id)
		AND NOT EXISTS (SELECT 1 FROM chat_members m WHERE m.channel_id = chat_admins.channel_id AND m.participant = OLD.agent_id AND m.guest = 1);
	UPDATE chat_channels SET version = version + 1, members_version = members_version + 1 WHERE group_id = OLD.group_id;
END;

CREATE TABLE "agent_group_owners" (
				group_id   INTEGER NOT NULL REFERENCES agent_groups(id) ON DELETE CASCADE,
				agent_id   TEXT NOT NULL,
				granted_at INTEGER NOT NULL,
				granted_by TEXT NOT NULL DEFAULT '',
				PRIMARY KEY (group_id, agent_id)
			) STRICT;

CREATE INDEX idx_agent_group_owners_agent
				ON agent_group_owners(agent_id);

CREATE TRIGGER chat_owner_joined_group AFTER INSERT ON agent_group_owners BEGIN
	UPDATE chat_channels SET version = version + 1, members_version = members_version + 1 WHERE group_id = NEW.group_id;
END;

CREATE TRIGGER chat_owner_left_group AFTER DELETE ON agent_group_owners BEGIN
	DELETE FROM chat_admins WHERE participant = OLD.agent_id
		AND channel_id IN (SELECT id FROM chat_channels WHERE group_id = OLD.group_id)
		AND NOT EXISTS (SELECT 1 FROM agent_group_members g WHERE g.group_id = OLD.group_id AND g.agent_id = OLD.agent_id)
		AND NOT EXISTS (SELECT 1 FROM chat_members m WHERE m.channel_id = chat_admins.channel_id AND m.participant = OLD.agent_id AND m.guest = 1);
	UPDATE chat_channels SET version = version + 1, members_version = members_version + 1 WHERE group_id = OLD.group_id;
END;

CREATE TABLE "agent_permissions" (
				agent_id   TEXT NOT NULL,
				slug       TEXT NOT NULL,
				granted_at INTEGER NOT NULL,
				granted_by TEXT NOT NULL DEFAULT '',
				effect     TEXT NOT NULL DEFAULT 'grant' CHECK (effect IN ('grant', 'deny')), scope_json TEXT NOT NULL DEFAULT ''
			CHECK(length(CAST(scope_json AS BLOB)) BETWEEN 0 AND 262144), birth_source TEXT NOT NULL DEFAULT ''
				CHECK(length(CAST(birth_source AS BLOB)) BETWEEN 0 AND 4096), grant_rule TEXT NOT NULL DEFAULT '',
				PRIMARY KEY (agent_id, slug)
			) STRICT;

CREATE INDEX idx_agent_permissions_slug
				ON agent_permissions(slug);

CREATE TABLE "agent_sudo_grants" (
				id          INTEGER PRIMARY KEY AUTOINCREMENT,
				agent_id    TEXT NOT NULL,
				slug        TEXT NOT NULL,
				granted_at  INTEGER NOT NULL,
				expires_at  INTEGER NOT NULL,
				granted_by  TEXT NOT NULL,
				reason      TEXT NOT NULL DEFAULT '',
				revoked_at  INTEGER
			, scope_json TEXT NOT NULL DEFAULT ''
			CHECK(length(CAST(scope_json AS BLOB)) BETWEEN 0 AND 262144), carried_id INTEGER NOT NULL DEFAULT 0, uses_limit INTEGER NOT NULL DEFAULT 0, uses_left INTEGER NOT NULL DEFAULT 0) STRICT;

CREATE INDEX idx_sudo_active
				ON agent_sudo_grants(agent_id, expires_at) WHERE revoked_at IS NULL;

CREATE TABLE "agent_notify_prefs" (
				agent_id   TEXT PRIMARY KEY,
				mode       TEXT NOT NULL CHECK (mode IN ('on', 'off')),
				updated_at INTEGER NOT NULL
			) STRICT;

CREATE TABLE "roles" (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			name          TEXT NOT NULL UNIQUE,
			descr         TEXT NOT NULL DEFAULT '',
			brief         TEXT NOT NULL DEFAULT '',
			spawn_profile TEXT NOT NULL DEFAULT '',
			harness       TEXT NOT NULL DEFAULT '',
			model         TEXT NOT NULL DEFAULT '',
			effort        TEXT NOT NULL DEFAULT '',
			sandbox       TEXT NOT NULL DEFAULT '',
			approval      TEXT NOT NULL DEFAULT '',
			permissions   TEXT NOT NULL DEFAULT '[]',
			created_at    INTEGER NOT NULL,
			updated_at    INTEGER NOT NULL
		, spawn_profile_id INTEGER, tools TEXT NOT NULL DEFAULT '') STRICT;

CREATE INDEX idx_roles_spawn_profile_id ON roles(spawn_profile_id);

CREATE TRIGGER stable_ref_role_profile_insert
			AFTER INSERT ON roles BEGIN
				UPDATE roles SET spawn_profile_id = COALESCE(NEW.spawn_profile_id,
					(SELECT id FROM spawn_profiles WHERE name = NEW.spawn_profile))
				 WHERE id = NEW.id;
			END;

CREATE TRIGGER stable_ref_role_profile_update
			AFTER UPDATE OF spawn_profile ON roles
			WHEN NEW.spawn_profile IS NOT OLD.spawn_profile BEGIN
				UPDATE roles SET spawn_profile_id = CASE
					WHEN NEW.spawn_profile_id IS NOT OLD.spawn_profile_id THEN NEW.spawn_profile_id
					ELSE (SELECT id FROM spawn_profiles WHERE name = NEW.spawn_profile) END
				 WHERE id = NEW.id;
			END;

CREATE TABLE "group_process_state" (
			group_id         INTEGER PRIMARY KEY,
			process          TEXT NOT NULL DEFAULT '[]',
			current_phase    TEXT NOT NULL DEFAULT '',
			phase_started_at INTEGER NOT NULL
		) STRICT;

CREATE TABLE "group_process_transitions" (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			group_id   INTEGER NOT NULL,
			from_phase TEXT NOT NULL DEFAULT '',
			to_phase   TEXT NOT NULL,
			at         INTEGER NOT NULL,
			actor      TEXT NOT NULL DEFAULT ''
		) STRICT;

CREATE INDEX idx_group_process_transitions_group
			ON group_process_transitions(group_id);

CREATE TABLE "group_wave_choreography" (
			group_id   INTEGER PRIMARY KEY,
			group_name TEXT NOT NULL,
			state      TEXT NOT NULL DEFAULT '{}',
			updated_at INTEGER NOT NULL
		, made_by_peer TEXT NOT NULL DEFAULT '') STRICT;

CREATE TABLE "access_requests" (
			id                TEXT PRIMARY KEY,
			perm              TEXT NOT NULL,
			conv_id           TEXT NOT NULL DEFAULT '',
			agent_id          TEXT NOT NULL DEFAULT '',
			conv_title        TEXT NOT NULL DEFAULT '',
			method            TEXT NOT NULL DEFAULT '',
			path              TEXT NOT NULL DEFAULT '',
			raw_query         TEXT NOT NULL DEFAULT '',
			body_preview      TEXT NOT NULL DEFAULT '',
			body_label        TEXT NOT NULL DEFAULT '',
			target_group      TEXT NOT NULL DEFAULT '',
			target_conv_id    TEXT NOT NULL DEFAULT '',
			target_conv_title TEXT NOT NULL DEFAULT '',
			auto_grantable    INTEGER NOT NULL DEFAULT 0,
			status            TEXT NOT NULL DEFAULT 'pending',
			created_at        INTEGER NOT NULL,
			deadline_at       INTEGER,
			decided_at        INTEGER
		) STRICT;

CREATE INDEX idx_access_requests_status_decided
			ON access_requests(status, decided_at, created_at);

CREATE TABLE "codex_usage_cache" (
			id          INTEGER PRIMARY KEY,
			data        TEXT NOT NULL DEFAULT '{}',
			observed_at INTEGER,
			updated_at  INTEGER,
			source      TEXT NOT NULL DEFAULT ''
		) STRICT;

CREATE TABLE "agent_prs" (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			agent_id    TEXT NOT NULL REFERENCES agents(agent_id) ON DELETE CASCADE,
			pr_url      TEXT NOT NULL,
			summary     TEXT NOT NULL DEFAULT '',
			state       TEXT NOT NULL DEFAULT '',
			created_at  INTEGER NOT NULL,
			updated_at  INTEGER NOT NULL, validated_repo_root TEXT NOT NULL DEFAULT '',
			UNIQUE(agent_id, pr_url)
		) STRICT;

CREATE INDEX idx_agent_prs_agent ON agent_prs(agent_id);

CREATE INDEX idx_agent_prs_state_updated ON agent_prs(state, updated_at);

CREATE TABLE "sandbox_profiles" (
			id               INTEGER PRIMARY KEY AUTOINCREMENT,
			name             TEXT NOT NULL UNIQUE,
			filesystem_json  TEXT NOT NULL DEFAULT '[]',
			environment_json TEXT NOT NULL DEFAULT '[]',
			created_at       INTEGER NOT NULL,
			updated_at       INTEGER NOT NULL
		, includes_json TEXT NOT NULL DEFAULT '[]', agent_directories_json TEXT NOT NULL DEFAULT '[]', network_access TEXT NOT NULL DEFAULT '', network_json TEXT NOT NULL DEFAULT '', unix_sockets_json TEXT NOT NULL DEFAULT '', filesystem_spellings_json TEXT NOT NULL DEFAULT '', resource_limits_json TEXT NOT NULL DEFAULT '{}', darwin_allow_mach_register INTEGER NOT NULL DEFAULT 0 CHECK (darwin_allow_mach_register IN (0, 1)), pre_launch_json TEXT NOT NULL DEFAULT '[]', filesystem_root TEXT NOT NULL DEFAULT '', harness_config TEXT NOT NULL DEFAULT '', tmpfs_json TEXT NOT NULL DEFAULT '[]', darwin_disable_keychain_write INTEGER NOT NULL DEFAULT 0 CHECK (darwin_disable_keychain_write IN (0, 1))) STRICT;

CREATE TABLE "agent_group_permissions" (
			group_id   INTEGER NOT NULL REFERENCES agent_groups(id) ON DELETE CASCADE,
			slug       TEXT NOT NULL,
			granted_at INTEGER NOT NULL,
			granted_by TEXT NOT NULL DEFAULT '', scope_json TEXT NOT NULL DEFAULT ''
			CHECK(length(CAST(scope_json AS BLOB)) BETWEEN 0 AND 262144), grant_rule TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (group_id, slug)
		) STRICT;

CREATE INDEX idx_agent_group_permissions_slug
			ON agent_group_permissions(slug);

CREATE TABLE "dashboard_session_grace" (
			token_hash TEXT PRIMARY KEY,
			expires_at INTEGER NOT NULL,
			created_at INTEGER NOT NULL
		) STRICT;

CREATE INDEX idx_dashboard_session_grace_expiry
			ON dashboard_session_grace(expires_at);

CREATE TABLE "agentd_idempotency" (
			request_key TEXT PRIMARY KEY,
			fingerprint TEXT NOT NULL,
			owner_id TEXT NOT NULL,
			state TEXT NOT NULL CHECK(state IN ('pending', 'completed')),
			status INTEGER NOT NULL DEFAULT 0,
			headers_json TEXT NOT NULL DEFAULT '',
			response_body BLOB,
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL
		) STRICT;

CREATE INDEX idx_agentd_idempotency_expiry
			ON agentd_idempotency(expires_at);

CREATE TABLE "spawn_harness_rules" (
			group_id       INTEGER NOT NULL DEFAULT 0,
			source_harness TEXT NOT NULL,
			target_harness TEXT NOT NULL,
			decision       TEXT NOT NULL CHECK (decision IN ('allow', 'deny')),
			reason         TEXT NOT NULL DEFAULT '',
			updated_at     INTEGER NOT NULL,
			PRIMARY KEY (group_id, source_harness, target_harness),
			CHECK (source_harness <> target_harness)
		) STRICT;

CREATE INDEX idx_spawn_harness_rules_group
			ON spawn_harness_rules(group_id);

CREATE TABLE "codex_telemetry_checkpoints" (
			session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
			data       TEXT NOT NULL,
			failure_count INTEGER NOT NULL DEFAULT 0 CHECK (failure_count >= 0),
			updated_at INTEGER NOT NULL
		) STRICT;

CREATE TABLE "subscription_usage_samples" (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			provider   TEXT NOT NULL,
			sampled_at INTEGER NOT NULL,
			UNIQUE(provider, sampled_at)
		) STRICT;

CREATE INDEX idx_subscription_usage_samples_sampled_at
			ON subscription_usage_samples(sampled_at);

CREATE TABLE "subscription_usage_windows" (
			sample_id        INTEGER NOT NULL REFERENCES subscription_usage_samples(id) ON DELETE CASCADE,
			window_name      TEXT NOT NULL,
			duration_seconds INTEGER NOT NULL DEFAULT 0,
			used_percent     REAL NOT NULL,
			resets_at        INTEGER,
			observed_at      INTEGER NOT NULL,
			source           TEXT NOT NULL DEFAULT '', excluded INTEGER NOT NULL DEFAULT 0 CHECK(excluded IN (0, 1)), used_units REAL NOT NULL DEFAULT 0, limit_units REAL NOT NULL DEFAULT 0,
			PRIMARY KEY(sample_id, window_name)
		) STRICT;

CREATE INDEX idx_subscription_usage_windows_resets_at ON subscription_usage_windows(resets_at);

CREATE TABLE "process_snippets" (
			id            TEXT PRIMARY KEY,
			name          TEXT NOT NULL,
			name_key      TEXT NOT NULL UNIQUE,
			envelope_json TEXT NOT NULL,
			revision      INTEGER NOT NULL CHECK(revision > 0),
			created_at    INTEGER NOT NULL,
			updated_at    INTEGER NOT NULL
		) STRICT;

CREATE INDEX idx_process_snippets_order
			ON process_snippets(name_key, id);

CREATE TABLE "agent_recovery" (
			agent_id TEXT PRIMARY KEY REFERENCES agents(agent_id) ON DELETE CASCADE,
			conv_id TEXT NOT NULL,
			predecessor_session_id TEXT NOT NULL,
			predecessor_generation TEXT NOT NULL,
			exit_event_id TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			reason_code TEXT NOT NULL DEFAULT '',
			consecutive_crashes INTEGER NOT NULL DEFAULT 0 CHECK(consecutive_crashes >= 0),
			backoff_step INTEGER NOT NULL DEFAULT 0 CHECK(backoff_step >= 0),
			next_attempt_at INTEGER,
			backoff_seconds INTEGER NOT NULL DEFAULT 0 CHECK(backoff_seconds >= 0),
			lease_token TEXT NOT NULL DEFAULT '',
			lease_expires_at INTEGER,
			attempt_started_at INTEGER,
			successor_session_id TEXT NOT NULL DEFAULT '',
			successor_generation TEXT NOT NULL DEFAULT '',
			last_exit_code INTEGER,
			last_exit_signal TEXT NOT NULL DEFAULT '',
			last_exit_at INTEGER,
			recovered_at INTEGER,
			healthy_since INTEGER,
			notified_crash INTEGER NOT NULL DEFAULT 0,
			notified_backoff INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL
		) STRICT;

CREATE INDEX idx_agent_recovery_due
			ON agent_recovery(status, next_attempt_at);

CREATE TABLE "conversation_resume_profiles" (
		conv_id      TEXT PRIMARY KEY,
		profile_json TEXT NOT NULL,
		updated_at   INTEGER NOT NULL
	) STRICT;

CREATE TABLE "process_runs" (
			id                     TEXT NOT NULL PRIMARY KEY
			                           CHECK(length(CAST(id AS BLOB)) BETWEEN 1 AND 128),
			template_ref           TEXT NOT NULL
			                           CHECK(length(CAST(template_ref AS BLOB)) BETWEEN 1 AND 512),
			template_snapshot_json TEXT NOT NULL
			                           CHECK(length(CAST(template_snapshot_json AS BLOB)) BETWEEN 1 AND 4194304),
			params_json            TEXT NOT NULL
			                           CHECK(length(CAST(params_json AS BLOB)) BETWEEN 1 AND 262144),
			status                 TEXT NOT NULL
			                           CHECK(length(CAST(status AS BLOB)) BETWEEN 1 AND 64),
			state_version          INTEGER NOT NULL CHECK(state_version > 0),
			checkpoint_json        TEXT NOT NULL
			                           CHECK(length(CAST(checkpoint_json AS BLOB)) BETWEEN 1 AND 4194304),
			created_at             INTEGER NOT NULL
			                           CHECK(length(CAST(created_at AS BLOB)) BETWEEN 1 AND 64),
			updated_at             INTEGER NOT NULL
			                           CHECK(length(CAST(updated_at AS BLOB)) BETWEEN 1 AND 64)
		, program_authorizations_json TEXT NOT NULL DEFAULT '[]'
			CHECK(length(CAST(program_authorizations_json AS BLOB)) BETWEEN 2 AND 262144), scope_kind TEXT NOT NULL DEFAULT 'none'
			CHECK(scope_kind IN ('none', 'group', 'agent')), scope_group_id INTEGER NOT NULL DEFAULT 0
			CHECK(scope_group_id >= 0), scope_agent_id TEXT NOT NULL DEFAULT ''
			CHECK(length(CAST(scope_agent_id AS BLOB)) <= 128), owner TEXT NOT NULL DEFAULT ''
			CHECK(length(CAST(owner AS BLOB)) <= 256), scope_state TEXT NOT NULL DEFAULT 'bound'
			CHECK(scope_state IN ('bound', 'orphaned')), paused_at INTEGER, paused_by TEXT NOT NULL DEFAULT ''
			CHECK(length(CAST(paused_by AS BLOB)) <= 256), task_id TEXT NOT NULL DEFAULT ''
			CHECK(length(CAST(task_id AS BLOB)) <= 128), made_by_peer TEXT NOT NULL DEFAULT '', made_by_act TEXT NOT NULL DEFAULT '') STRICT;

CREATE INDEX idx_process_runs_active
			ON process_runs(id)
			WHERE status NOT IN ('completed', 'failed', 'canceled');

CREATE INDEX idx_process_runs_scope_group
			ON process_runs(scope_group_id, id) WHERE scope_kind = 'group';

CREATE INDEX idx_process_runs_scope_agent
			ON process_runs(scope_agent_id, id) WHERE scope_kind = 'agent';

CREATE INDEX idx_process_runs_scope_recent
			ON process_runs(scope_kind, scope_group_id, scope_agent_id, updated_at)
			WHERE scope_kind != 'none';

CREATE INDEX process_runs_task ON process_runs(task_id) WHERE task_id <> '';

CREATE TABLE "process_run_events" (
			run_id       TEXT NOT NULL REFERENCES process_runs(id) ON DELETE CASCADE
			                 CHECK(length(CAST(run_id AS BLOB)) BETWEEN 1 AND 128),
			sequence     INTEGER NOT NULL CHECK(sequence > 0),
			occurred_at  INTEGER NOT NULL
			                 CHECK(length(CAST(occurred_at AS BLOB)) BETWEEN 1 AND 64),
			node_id      TEXT NOT NULL DEFAULT ''
			                 CHECK(length(CAST(node_id AS BLOB)) <= 256),
			kind         TEXT NOT NULL
			                 CHECK(length(CAST(kind AS BLOB)) BETWEEN 1 AND 128),
			payload_json TEXT NOT NULL
			                 CHECK(length(CAST(payload_json AS BLOB)) BETWEEN 1 AND 262144),
			actor        TEXT NOT NULL DEFAULT ''
			                 CHECK(length(CAST(actor AS BLOB)) <= 256),
			PRIMARY KEY (run_id, sequence)
		) STRICT;

CREATE TABLE "browser_notifications" (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL DEFAULT '',
			title      TEXT NOT NULL,
			body       TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL
		) STRICT;

CREATE INDEX idx_browser_notifications_created
			ON browser_notifications(created_at);

CREATE TABLE "opencode_runtimes" (
			session_id TEXT PRIMARY KEY,
			conv_id    TEXT NOT NULL DEFAULT '',
			server_url TEXT NOT NULL,
			password   TEXT NOT NULL,
			pid        INTEGER NOT NULL DEFAULT 0,
			cwd        TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		, permission_json TEXT NOT NULL DEFAULT '', sandbox_implementation TEXT NOT NULL DEFAULT 'harness-builtin', sandbox_launch_spec_json TEXT NOT NULL DEFAULT '', transport TEXT NOT NULL DEFAULT 'loopback-tcp', control_socket_path TEXT NOT NULL DEFAULT '', control_socket_device INTEGER NOT NULL DEFAULT 0, control_socket_inode INTEGER NOT NULL DEFAULT 0, resource_cgroup_dir TEXT NOT NULL DEFAULT '', execution_boundary_json TEXT NOT NULL DEFAULT '') STRICT;

CREATE TABLE "opencode_usage_activity" (
			session_id  TEXT NOT NULL,
			message_id  TEXT NOT NULL,
			conv_id     TEXT NOT NULL DEFAULT '',
			provider_id TEXT NOT NULL,
			model_id    TEXT NOT NULL,
			observed_at INTEGER NOT NULL,
			PRIMARY KEY (session_id, message_id)
		) STRICT;

CREATE INDEX idx_opencode_usage_activity_observed
			ON opencode_usage_activity(observed_at, provider_id);

CREATE INDEX idx_opencode_usage_activity_conv_message
			ON opencode_usage_activity(conv_id, message_id);

CREATE TABLE "opencode_usage_step_removals" (
			conv_id    TEXT NOT NULL,
			message_id TEXT NOT NULL,
			removed_at INTEGER NOT NULL,
			PRIMARY KEY (conv_id, message_id)
		) STRICT;

CREATE INDEX idx_opencode_usage_step_removals_removed
			ON opencode_usage_step_removals(removed_at);

CREATE TABLE "opencode_agent_state_allocations" (
			agent_id  TEXT PRIMARY KEY,
			mode      TEXT NOT NULL CHECK (mode IN ('private', 'legacy-shared')),
			state_root TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			CHECK (
				(mode = 'private' AND state_root <> '') OR
				(mode = 'legacy-shared' AND state_root = '')
			)
		) STRICT;

CREATE TABLE "agent_standing_orders" (
			id                INTEGER PRIMARY KEY AUTOINCREMENT,
			name              TEXT    NOT NULL DEFAULT '',
			revision          INTEGER NOT NULL DEFAULT 1,
			owner_agent       TEXT    NOT NULL DEFAULT '',
			target_kind       TEXT    NOT NULL DEFAULT 'conv',
			target_agent      TEXT    NOT NULL DEFAULT '',
			group_id          INTEGER NOT NULL DEFAULT 0,
			target_role       TEXT    NOT NULL DEFAULT '',
			summary           TEXT    NOT NULL DEFAULT '',
			trigger_event     TEXT    NOT NULL DEFAULT '',
			trigger_sources   TEXT    NOT NULL DEFAULT '',
			timing            TEXT    NOT NULL DEFAULT 'next-turn',
			cadence           TEXT    NOT NULL DEFAULT 'always',
			enabled           INTEGER NOT NULL DEFAULT 1,
			disabled_reason   TEXT    NOT NULL DEFAULT '',
			operator_authored INTEGER NOT NULL DEFAULT 0,
			created_at        INTEGER    NOT NULL,
			updated_at        INTEGER
		, cooldown_seconds INTEGER NOT NULL DEFAULT 0, match_field TEXT NOT NULL DEFAULT '', match_regex TEXT NOT NULL DEFAULT '', row_version INTEGER NOT NULL DEFAULT 1, debounce_seconds INTEGER NOT NULL DEFAULT 0, made_by_peer TEXT NOT NULL DEFAULT '', made_by_act TEXT NOT NULL DEFAULT '') STRICT;

CREATE INDEX idx_agent_standing_orders_owner
			ON agent_standing_orders(owner_agent);

CREATE INDEX idx_agent_standing_orders_group
			ON agent_standing_orders(group_id);

CREATE UNIQUE INDEX idx_agent_standing_orders_name
			ON agent_standing_orders(name);

CREATE INDEX idx_agent_standing_orders_enabled_trigger
		ON agent_standing_orders(enabled, trigger_event);

CREATE TABLE "agent_standing_order_deliveries" (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			order_id       INTEGER NOT NULL,
			order_revision INTEGER NOT NULL DEFAULT 0,
			target_conv    TEXT    NOT NULL DEFAULT '',
			epoch          TEXT    NOT NULL DEFAULT '',
			outcome        TEXT    NOT NULL DEFAULT '',
			transport      TEXT    NOT NULL DEFAULT '',
			harness        TEXT    NOT NULL DEFAULT '',
			detail         TEXT    NOT NULL DEFAULT '',
			created_at     INTEGER    NOT NULL
		, target_agent TEXT NOT NULL DEFAULT '') STRICT;

CREATE INDEX idx_agent_standing_order_deliveries_order
			ON agent_standing_order_deliveries(order_id, created_at);

CREATE INDEX idx_agent_standing_order_deliveries_epoch
			ON agent_standing_order_deliveries(order_id, order_revision, target_conv, epoch);

CREATE INDEX idx_agent_standing_order_deliveries_cooldown
		ON agent_standing_order_deliveries(
			order_id, order_revision, target_agent, id
		);

CREATE TABLE "agent_standing_order_turn_origins" (
			target_agent TEXT PRIMARY KEY,
			target_conv  TEXT NOT NULL,
			message_id   INTEGER NOT NULL CHECK(message_id > 0),
			opencode_message_id TEXT NOT NULL,
			state        TEXT NOT NULL CHECK(state IN ('pending', 'active')),
			armed_at     INTEGER NOT NULL,
			expires_at   INTEGER NOT NULL
		) STRICT;

CREATE TABLE "agent_standing_order_debounce" (
			order_id       INTEGER NOT NULL
			               REFERENCES agent_standing_orders(id) ON DELETE CASCADE,
			order_revision INTEGER NOT NULL,
			target_agent   TEXT NOT NULL,
			target_conv    TEXT NOT NULL,
			epoch          TEXT NOT NULL DEFAULT '',
			harness        TEXT NOT NULL,
			detail         TEXT NOT NULL DEFAULT '',
			due_at         INTEGER NOT NULL,
			max_due_at     INTEGER NOT NULL,
			updated_at     INTEGER NOT NULL,
			PRIMARY KEY (order_id, target_agent)
		) STRICT;

CREATE INDEX idx_agent_standing_order_debounce_due
			ON agent_standing_order_debounce(due_at);

CREATE TABLE "agent_standing_order_group_scopes" (
			order_id  INTEGER NOT NULL
			          REFERENCES agent_standing_orders(id) ON DELETE CASCADE,
			group_id  INTEGER NOT NULL
			          REFERENCES agent_groups(id) ON DELETE CASCADE,
			created_at INTEGER NOT NULL,
			PRIMARY KEY (order_id, group_id)
		) STRICT;

CREATE INDEX idx_agent_standing_order_group_scopes_group
			ON agent_standing_order_group_scopes(group_id, order_id);

CREATE TABLE agent_routes (
			id TEXT PRIMARY KEY,
			group_id INTEGER NOT NULL REFERENCES agent_groups(id) ON DELETE CASCADE,
			publisher_agent_id TEXT NOT NULL REFERENCES agents(agent_id) ON DELETE CASCADE,
			publisher_conv_id TEXT NOT NULL DEFAULT '',
			publisher_launch_generation TEXT NOT NULL,
			group_generation INTEGER NOT NULL,
			name TEXT NOT NULL,
			transport TEXT NOT NULL,
			target TEXT NOT NULL,
			state TEXT NOT NULL CHECK(state IN ('ready', 'draining', 'withdrawn', 'publisher-lost')),
			created_at INTEGER NOT NULL,
			withdrawn_at INTEGER,
			withdraw_reason TEXT NOT NULL DEFAULT '',
			UNIQUE(group_id, publisher_agent_id, name)
		) STRICT;

CREATE INDEX idx_agent_routes_group_state ON agent_routes(group_id, state);

CREATE INDEX idx_agent_routes_publisher ON agent_routes(publisher_agent_id, state);

CREATE TABLE agent_route_leases (
			id TEXT PRIMARY KEY,
			route_id TEXT NOT NULL REFERENCES agent_routes(id) ON DELETE CASCADE,
			consumer_agent_id TEXT NOT NULL REFERENCES agents(agent_id) ON DELETE CASCADE,
			consumer_conv_id TEXT NOT NULL DEFAULT '',
			consumer_launch_generation TEXT NOT NULL,
			group_generation INTEGER NOT NULL,
			state TEXT NOT NULL CHECK(state IN ('open', 'closed')),
			opened_at INTEGER NOT NULL,
			closed_at INTEGER
		) STRICT;

CREATE INDEX idx_agent_route_leases_route_state ON agent_route_leases(route_id, state);

CREATE INDEX idx_agent_route_leases_consumer ON agent_route_leases(consumer_agent_id, state);

CREATE TABLE agent_route_audit (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			at INTEGER NOT NULL,
			action TEXT NOT NULL,
			result TEXT NOT NULL,
			group_id INTEGER,
			route_id TEXT NOT NULL DEFAULT '',
			lease_id TEXT NOT NULL DEFAULT '',
			actor_agent_id TEXT NOT NULL DEFAULT '',
			actor_conv_id TEXT NOT NULL DEFAULT '',
			detail TEXT NOT NULL DEFAULT ''
		) STRICT;

CREATE INDEX idx_agent_route_audit_route ON agent_route_audit(route_id, at);

CREATE TABLE "human_message_attachments" (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			message_id   INTEGER NOT NULL REFERENCES human_messages(id) ON DELETE CASCADE,
			seq          INTEGER NOT NULL DEFAULT 0,
			filename     TEXT NOT NULL,
			content_type TEXT NOT NULL DEFAULT 'application/octet-stream',
			size_bytes   INTEGER NOT NULL,
			storage_path TEXT NOT NULL
		) STRICT;

CREATE INDEX idx_human_message_attachments_message
		ON human_message_attachments(message_id, seq, id);

CREATE TABLE darwin_route_launches (
			agent_id TEXT NOT NULL,
			conv_id TEXT NOT NULL,
			launch_generation TEXT NOT NULL,
			slots TEXT NOT NULL,
			state TEXT NOT NULL CHECK(state IN ('pending', 'active', 'closed')),
			created_at INTEGER NOT NULL,
			closed_at INTEGER,
			PRIMARY KEY(agent_id, conv_id, launch_generation)
		) STRICT;

CREATE INDEX idx_darwin_route_launches_identity
			ON darwin_route_launches(agent_id, conv_id, launch_generation, state);

CREATE TABLE darwin_route_slot_claims (
			slot INTEGER NOT NULL CHECK(slot BETWEEN 1 AND 65535),
			agent_id TEXT NOT NULL,
			conv_id TEXT NOT NULL,
			launch_generation TEXT NOT NULL,
			state TEXT NOT NULL CHECK(state IN ('pending', 'active')),
			created_at INTEGER NOT NULL,
			PRIMARY KEY(slot),
			UNIQUE(agent_id, conv_id, launch_generation, slot)
		) STRICT;

CREATE INDEX idx_darwin_route_slot_claims_identity
			ON darwin_route_slot_claims(agent_id, conv_id, launch_generation, state);

CREATE TABLE copilot_usage_snapshots (
			session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
			conv_id TEXT NOT NULL,
			last_event_id INTEGER NOT NULL CHECK (last_event_id >= 0),
			last_turn_index INTEGER NOT NULL DEFAULT 0,
			model TEXT NOT NULL DEFAULT '',
			reasoning_effort TEXT NOT NULL DEFAULT '',
			finish_reason TEXT NOT NULL DEFAULT '',
			requests INTEGER NOT NULL DEFAULT 0,
			input_tokens INTEGER NOT NULL DEFAULT 0,
			output_tokens INTEGER NOT NULL DEFAULT 0,
			cache_read_tokens INTEGER NOT NULL DEFAULT 0,
			cache_write_tokens INTEGER NOT NULL DEFAULT 0,
			reasoning_tokens INTEGER NOT NULL DEFAULT 0,
			total_nano_aiu INTEGER,
			request_multiplier REAL,
			last_call_input_tokens INTEGER NOT NULL DEFAULT 0,
			last_call_output_tokens INTEGER NOT NULL DEFAULT 0,
			last_call_cache_read_tokens INTEGER NOT NULL DEFAULT 0,
			last_call_cache_write_tokens INTEGER NOT NULL DEFAULT 0,
			last_duration_ms INTEGER NOT NULL DEFAULT 0,
			last_time_to_first_token_ms INTEGER NOT NULL DEFAULT 0,
			last_inter_token_latency_ms INTEGER NOT NULL DEFAULT 0,
			last_call_stamp_text TEXT NOT NULL DEFAULT '',
			observed_at INTEGER NOT NULL
		, fold_version INTEGER NOT NULL) STRICT;

CREATE INDEX idx_copilot_usage_snapshots_conv
			ON copilot_usage_snapshots(conv_id);

CREATE TABLE copilot_api_runtimes (
			conv_id TEXT PRIMARY KEY,
			port INTEGER NOT NULL CHECK (port > 0 AND port <= 65535),
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		) STRICT
	;

CREATE TABLE agent_cron_messages (
			message_id INTEGER PRIMARY KEY
			           REFERENCES agent_messages(id) ON DELETE CASCADE,
			cron_job_id INTEGER NOT NULL CHECK(cron_job_id > 0)
		);

CREATE INDEX idx_agent_cron_messages_job
			ON agent_cron_messages(cron_job_id);

CREATE TABLE agent_lineage (
			child_agent_id  TEXT PRIMARY KEY,
			parent_agent_id TEXT NOT NULL,
			spawned_at      INTEGER NOT NULL
		) STRICT;

CREATE INDEX idx_agent_lineage_parent
			ON agent_lineage(parent_agent_id, child_agent_id);

CREATE TABLE copilot_model_catalog (
			model_id                  TEXT PRIMARY KEY,
			max_context_window_tokens INTEGER NOT NULL DEFAULT 0 CHECK (max_context_window_tokens >= 0),
			max_prompt_tokens         INTEGER NOT NULL DEFAULT 0 CHECK (max_prompt_tokens >= 0),
			max_output_tokens         INTEGER NOT NULL DEFAULT 0 CHECK (max_output_tokens >= 0),
			fetched_at                INTEGER NOT NULL,
			raw_json                  TEXT NOT NULL DEFAULT ''
		, long_context_max_prompt_tokens INTEGER NOT NULL DEFAULT 0 CHECK (long_context_max_prompt_tokens >= 0), enriched_json TEXT NOT NULL DEFAULT '') STRICT;

CREATE TABLE codex_app_server_runtimes (
			generation TEXT PRIMARY KEY,
			launch_id TEXT NOT NULL,
			agent_id TEXT NOT NULL,
			conv_id TEXT NOT NULL DEFAULT '',
			thread_id TEXT NOT NULL DEFAULT '',
			socket_path TEXT NOT NULL UNIQUE,
			server_pid INTEGER NOT NULL DEFAULT 0,
			codex_version TEXT NOT NULL DEFAULT '',
			state TEXT NOT NULL,
			detail TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		) STRICT;

CREATE INDEX idx_codex_app_server_runtime_conv
			ON codex_app_server_runtimes(conv_id);

CREATE INDEX idx_codex_app_server_runtime_agent
			ON codex_app_server_runtimes(agent_id);

CREATE TRIGGER codex_app_server_capability_terminal_cleanup
		AFTER UPDATE OF state ON codex_app_server_runtimes
		WHEN NEW.state IN ('unavailable', 'dead')
		BEGIN
			DELETE FROM codex_app_server_capabilities WHERE generation = NEW.generation;
		END;

CREATE TABLE codex_app_server_capabilities (
			generation TEXT PRIMARY KEY,
			capability TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			FOREIGN KEY (generation) REFERENCES codex_app_server_runtimes(generation) ON DELETE CASCADE
		) STRICT;

CREATE TABLE codex_native_permission_profiles (
			generation   TEXT PRIMARY KEY,
			profile_name TEXT NOT NULL UNIQUE,
			profile_toml TEXT NOT NULL,
			cleanup_pending INTEGER NOT NULL DEFAULT 0 CHECK (cleanup_pending IN (0, 1)),
			created_at   INTEGER NOT NULL
		, owner_agent_id TEXT NOT NULL DEFAULT '', owner_conv_id TEXT NOT NULL DEFAULT '', launch_id TEXT NOT NULL DEFAULT '', launch_ready INTEGER NOT NULL DEFAULT 0 CHECK (launch_ready IN (0, 1))) STRICT;

CREATE TABLE trigger_firings (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			rule_id INTEGER REFERENCES trigger_rules(id) ON DELETE SET NULL,
			rule_revision INTEGER NOT NULL,
			event_id INTEGER NOT NULL REFERENCES trigger_pr_events(id) ON DELETE CASCADE,
			event_ref TEXT NOT NULL,
			outcome TEXT NOT NULL,
			detail TEXT NOT NULL DEFAULT '',
			started_at INTEGER NOT NULL,
			finished_at INTEGER,
			UNIQUE(rule_id, rule_revision, event_id)
		) STRICT;

CREATE INDEX idx_trigger_firings_rule ON trigger_firings(rule_id, started_at DESC);

CREATE TABLE trigger_action_outcomes (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			firing_id INTEGER NOT NULL REFERENCES trigger_firings(id) ON DELETE CASCADE,
			action_index INTEGER NOT NULL,
			action_type TEXT NOT NULL,
			outcome TEXT NOT NULL,
			detail TEXT NOT NULL DEFAULT '',
			spawned_agent TEXT NOT NULL DEFAULT '',
			message_id INTEGER,
			created_at INTEGER NOT NULL,
			UNIQUE(firing_id, action_index)
		) STRICT;

CREATE TABLE daemon_spawn_history (
			principal TEXT NOT NULL,
			spawned_at INTEGER NOT NULL
		) STRICT;

CREATE INDEX idx_daemon_spawn_history_principal
			ON daemon_spawn_history(principal, spawned_at);

CREATE TABLE trigger_pr_observations (
			agent_pr_id INTEGER PRIMARY KEY REFERENCES agent_prs(id) ON DELETE CASCADE,
			event_sequence INTEGER NOT NULL DEFAULT 1,
			ci_state TEXT NOT NULL DEFAULT '',
			ci_observed_at INTEGER,
			ci_polled_at INTEGER,
			branch_context TEXT NOT NULL DEFAULT '',
			updated_at INTEGER NOT NULL
		) STRICT;

CREATE TABLE trigger_workers (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			rule_id INTEGER REFERENCES trigger_rules(id) ON DELETE SET NULL,
			firing_id INTEGER REFERENCES trigger_firings(id) ON DELETE SET NULL,
			cron_job_id INTEGER REFERENCES agent_cron_jobs(id) ON DELETE SET NULL,
			cron_run_id INTEGER REFERENCES agent_cron_runs(id) ON DELETE SET NULL,
			action_index INTEGER NOT NULL,
			agent_id TEXT NOT NULL UNIQUE,
			conv_id TEXT NOT NULL DEFAULT '',
			state TEXT NOT NULL DEFAULT 'reserved' CHECK (state IN ('reserved','pending','live','failed','exited','deadline_exceeded','replaced','interrupted')),
			pending_label TEXT NOT NULL DEFAULT '',
			deadline_at INTEGER,
			created_at INTEGER NOT NULL,
			completed_at INTEGER,
			detail TEXT NOT NULL DEFAULT '',
			CHECK (rule_id IS NULL OR cron_job_id IS NULL)
		) STRICT;

CREATE INDEX idx_trigger_workers_rule_live ON trigger_workers(rule_id,state);

CREATE INDEX idx_trigger_workers_cron_live ON trigger_workers(cron_job_id,state);

CREATE TABLE trigger_dwell_states (
			rule_id INTEGER NOT NULL REFERENCES trigger_rules(id) ON DELETE CASCADE,
			agent_id TEXT NOT NULL,
			rule_revision INTEGER NOT NULL,
			episode INTEGER NOT NULL DEFAULT 0 CHECK (episode >= 0),
			result TEXT NOT NULL CHECK (result IN ('true','false','unknown')),
			detail TEXT NOT NULL DEFAULT '',
			harness TEXT NOT NULL DEFAULT '',
			fact_observed_at INTEGER,
			true_since INTEGER,
			fired_at INTEGER,
			updated_at INTEGER NOT NULL,
			PRIMARY KEY(rule_id, agent_id)
		) STRICT;

CREATE INDEX idx_trigger_dwell_states_due ON trigger_dwell_states(result, true_since, fired_at);

CREATE TABLE session_execution_boundaries (
		session_id    TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
		boundary_json TEXT NOT NULL
	) STRICT;

CREATE TABLE awb_ready_dispatches (
		process TEXT PRIMARY KEY,
		workspace TEXT NOT NULL,
		issue_id TEXT NOT NULL,
		phase TEXT NOT NULL CHECK (phase IN ('selected','claimed','spawned')),
		agent_id TEXT NOT NULL,
		latest_error TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL,
		UNIQUE(workspace, issue_id)
	) STRICT;

CREATE TABLE federation_peers (
	instance_id TEXT PRIMARY KEY,
	pubkey      BLOB NOT NULL,
	label       TEXT NOT NULL DEFAULT '',
	name        TEXT NOT NULL DEFAULT '',
	trusted_at  INTEGER NOT NULL
, trust_level TEXT NOT NULL DEFAULT 'restricted' CHECK(trust_level IN ('restricted', 'unrestricted'))) STRICT;

CREATE UNIQUE INDEX idx_federation_peers_label
	ON federation_peers(label) WHERE label != '';

CREATE TRIGGER federation_peer_human_chat_restricted AFTER UPDATE OF trust_level ON federation_peers
			WHEN NEW.trust_level != OLD.trust_level BEGIN
				UPDATE federation_peer_human_chat SET told = 0 WHERE peer = NEW.instance_id;
			END;

CREATE TRIGGER federation_peer_human_chat_gone AFTER DELETE ON federation_peers BEGIN
				UPDATE federation_peer_human_chat SET told = 0 WHERE peer = OLD.instance_id;
			END;

CREATE TABLE federation_catalogs (
	peer        TEXT PRIMARY KEY,
	payload     TEXT NOT NULL,
	received_at INTEGER NOT NULL
) STRICT;

CREATE TABLE federation_outbox (
	envelope_id     TEXT PRIMARY KEY,
	kind            TEXT NOT NULL,
	to_instance     TEXT NOT NULL,
	to_agent        TEXT NOT NULL DEFAULT '',
	to_label        TEXT NOT NULL DEFAULT '',
	from_conv       TEXT NOT NULL DEFAULT '',
	from_agent      TEXT NOT NULL DEFAULT '',
	in_reply_to     TEXT NOT NULL DEFAULT '',
	subject         TEXT NOT NULL DEFAULT '',
	body_preview    TEXT NOT NULL DEFAULT '',
	sealed          BLOB NOT NULL,
	state           TEXT NOT NULL,
	attempts        INTEGER NOT NULL DEFAULT 0,
	next_attempt_at INTEGER NOT NULL,
	last_error      TEXT NOT NULL DEFAULT '',
	created_at      INTEGER NOT NULL,
	expires_at      INTEGER NOT NULL,
	updated_at      INTEGER NOT NULL
) STRICT;

CREATE INDEX idx_federation_outbox_state
	ON federation_outbox(state, next_attempt_at);

CREATE TABLE federation_inbound (
	message_id    INTEGER PRIMARY KEY REFERENCES agent_messages(id) ON DELETE CASCADE,
	envelope_id   TEXT NOT NULL,
	from_instance TEXT NOT NULL,
	from_agent    TEXT NOT NULL DEFAULT '',
	from_name     TEXT NOT NULL DEFAULT '',
	received_at   INTEGER NOT NULL
) STRICT;

CREATE INDEX idx_federation_inbound_envelope
	ON federation_inbound(from_instance, envelope_id);

CREATE TABLE federation_seen (
	from_instance TEXT NOT NULL,
	envelope_id   TEXT NOT NULL,
	expires_at    INTEGER NOT NULL,
	PRIMARY KEY (from_instance, envelope_id)
) STRICT;

CREATE TABLE federation_spawn_requests (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	from_instance TEXT NOT NULL,
	envelope_id   TEXT NOT NULL,
	from_agent    TEXT NOT NULL DEFAULT '',
	from_name     TEXT NOT NULL DEFAULT '',
	group_id      INTEGER NOT NULL,
	group_name    TEXT NOT NULL,
	name          TEXT NOT NULL DEFAULT '',
	role          TEXT NOT NULL DEFAULT '',
	brief         TEXT NOT NULL DEFAULT '',
	status        TEXT NOT NULL,
	result_agent  TEXT NOT NULL DEFAULT '',
	reason        TEXT NOT NULL DEFAULT '',
	created_at    INTEGER NOT NULL,
	expires_at    INTEGER NOT NULL,
	decided_at    INTEGER, launch_label TEXT NOT NULL DEFAULT '', launch_started_at INTEGER, automatic INTEGER NOT NULL DEFAULT 0, notice_sent INTEGER NOT NULL DEFAULT 0, result_sent INTEGER NOT NULL DEFAULT 0, placement_version INTEGER NOT NULL DEFAULT 0, requirements TEXT NOT NULL DEFAULT '', credentials TEXT NOT NULL DEFAULT '', model_lease TEXT NOT NULL DEFAULT '', requested_profile TEXT NOT NULL DEFAULT '', launch_overrides TEXT NOT NULL DEFAULT '', chat TEXT NOT NULL DEFAULT '', chat_result TEXT NOT NULL DEFAULT '',
	UNIQUE (from_instance, envelope_id)
) STRICT;

CREATE INDEX idx_federation_spawn_requests_status
	ON federation_spawn_requests(status, from_instance);

CREATE TABLE federation_route_mirrors (
	route_id      TEXT PRIMARY KEY REFERENCES agent_routes(id) ON DELETE CASCADE,
	peer          TEXT NOT NULL,
	remote_route  TEXT NOT NULL,
	remote_label  TEXT NOT NULL DEFAULT '',
	created_at    INTEGER NOT NULL
) STRICT;

CREATE TABLE federation_route_proxies (
	lease_id      TEXT PRIMARY KEY REFERENCES agent_route_leases(id) ON DELETE CASCADE,
	peer          TEXT NOT NULL,
	route_id      TEXT NOT NULL,
	created_at    INTEGER NOT NULL
) STRICT;

CREATE TABLE federation_peer_grants (
 peer TEXT NOT NULL REFERENCES federation_peers(instance_id) ON DELETE CASCADE,
 slug TEXT NOT NULL,
 scope TEXT NOT NULL DEFAULT '',
 spawn_policy TEXT NOT NULL DEFAULT '{}',
 created_at INTEGER NOT NULL, expires_at INTEGER,
 PRIMARY KEY(peer, slug, scope)
 ) STRICT;

CREATE TABLE federation_auto_workers (
 request_id INTEGER PRIMARY KEY REFERENCES federation_spawn_requests(id) ON DELETE CASCADE,
 peer TEXT NOT NULL,
 agent_id TEXT NOT NULL
 ) STRICT;

CREATE TABLE agent_startup_snapshots (
			agent_id          TEXT PRIMARY KEY,
			spawn_group_id    INTEGER NOT NULL DEFAULT 0,
			spawned_by_agent  TEXT NOT NULL DEFAULT '',
			include_group_ctx INTEGER NOT NULL DEFAULT 1,
			profile_context   TEXT NOT NULL DEFAULT '',
			worktree_path     TEXT NOT NULL DEFAULT '',
			worktree_branch   TEXT NOT NULL DEFAULT '',
			brief_message_id  INTEGER NOT NULL DEFAULT 0,
			created_at        INTEGER NOT NULL
		) STRICT;

CREATE TABLE federation_bundle_offers (
 id TEXT NOT NULL,
 peer TEXT NOT NULL,
 direction TEXT NOT NULL CHECK(direction IN ('in','out')),
 kind TEXT NOT NULL,
 descriptor TEXT NOT NULL,
 bytes INTEGER NOT NULL,
 state TEXT NOT NULL CHECK(state IN ('pending','ready','applied','declined','expired')),
 last_error TEXT NOT NULL DEFAULT '',
 result_queued INTEGER NOT NULL DEFAULT 0,
 created_at INTEGER NOT NULL,
 expires_at INTEGER NOT NULL, group_id INTEGER NOT NULL DEFAULT 0, sender_agent TEXT NOT NULL DEFAULT '', import_agent TEXT NOT NULL DEFAULT '', import_label TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(direction,peer,id)
 ) STRICT;

CREATE INDEX idx_federation_bundle_offer_expiry ON federation_bundle_offers(state,expires_at);

CREATE TABLE federation_agent_moves (
 direction TEXT NOT NULL, peer TEXT NOT NULL, id TEXT NOT NULL,
 source_agent TEXT NOT NULL, state TEXT NOT NULL, payload TEXT NOT NULL,
 PRIMARY KEY(direction,peer,id));

CREATE UNIQUE INDEX federation_agent_moves_active_source ON federation_agent_moves(source_agent)
 WHERE direction='out' AND state IN ('awaiting_confirmation','confirmed','retiring','blocked');

CREATE TABLE federation_node_groups(id TEXT PRIMARY KEY,name TEXT NOT NULL UNIQUE,created_at INTEGER NOT NULL) STRICT;

CREATE TABLE federation_node_group_members(group_id TEXT NOT NULL REFERENCES federation_node_groups(id) ON DELETE CASCADE,peer TEXT NOT NULL REFERENCES federation_peers(instance_id) ON DELETE CASCADE,PRIMARY KEY(group_id,peer)) STRICT;

CREATE TABLE federation_node_group_grants(group_id TEXT NOT NULL REFERENCES federation_node_groups(id) ON DELETE CASCADE,slug TEXT NOT NULL,scope TEXT NOT NULL DEFAULT '',spawn_policy TEXT NOT NULL DEFAULT '{}',created_at INTEGER NOT NULL,PRIMARY KEY(group_id,slug,scope)) STRICT;

CREATE TABLE federation_node_profiles(id TEXT PRIMARY KEY,name TEXT NOT NULL UNIQUE,revision INTEGER NOT NULL,definition TEXT NOT NULL,created_at INTEGER NOT NULL) STRICT;

CREATE TABLE federation_node_profile_default(singleton INTEGER PRIMARY KEY CHECK(singleton=1),profile_id TEXT NOT NULL REFERENCES federation_node_profiles(id)) STRICT;

CREATE TABLE federation_node_profile_assignments(peer TEXT PRIMARY KEY REFERENCES federation_peers(instance_id) ON DELETE CASCADE,profile_id TEXT NOT NULL REFERENCES federation_node_profiles(id),snapshot TEXT NOT NULL) STRICT;

CREATE TABLE federation_worker_defaults(agent_id TEXT PRIMARY KEY,snapshot TEXT NOT NULL) STRICT;

CREATE TABLE federation_enroll_tokens(id TEXT PRIMARY KEY,public_token TEXT NOT NULL,secret_hash BLOB NOT NULL,profile_id TEXT NOT NULL,profile_revision INTEGER NOT NULL,max_uses INTEGER NOT NULL,used_count INTEGER NOT NULL DEFAULT 0,revoked INTEGER NOT NULL DEFAULT 0,created_at INTEGER NOT NULL,expires_at INTEGER NOT NULL) STRICT;

CREATE TABLE federation_enrollments(direction TEXT NOT NULL,token_id TEXT NOT NULL,peer TEXT NOT NULL,peer_key BLOB NOT NULL,local_key BLOB NOT NULL,public_token TEXT NOT NULL,retired INTEGER NOT NULL DEFAULT 0,created_at INTEGER NOT NULL,PRIMARY KEY(direction,token_id,peer)) STRICT;

CREATE TABLE federation_repos (
 id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, revision INTEGER NOT NULL,
 definition TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1);

CREATE TABLE federation_jobs (
 id TEXT PRIMARY KEY, direction TEXT NOT NULL, peer TEXT NOT NULL,
 fingerprint TEXT NOT NULL, state TEXT NOT NULL, request TEXT NOT NULL,
 repo_id TEXT NOT NULL DEFAULT '', repo_revision INTEGER NOT NULL DEFAULT 0,
 worker_id TEXT NOT NULL DEFAULT '', caller_agent TEXT NOT NULL DEFAULT '', result TEXT NOT NULL DEFAULT '{}',
 created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL) STRICT;

CREATE INDEX federation_jobs_reservations ON federation_jobs(direction,state);

CREATE TABLE federation_teleports (
 direction TEXT NOT NULL, peer TEXT NOT NULL, offer TEXT NOT NULL,
 chain TEXT NOT NULL, source_agent TEXT NOT NULL, target_agent TEXT NOT NULL DEFAULT '',
 created_at INTEGER NOT NULL, state TEXT NOT NULL, snapshot TEXT NOT NULL,
 PRIMARY KEY(direction,peer,offer)) STRICT;

CREATE INDEX federation_teleports_rates ON federation_teleports(direction,source_agent,created_at);

CREATE INDEX federation_teleports_peer_rates ON federation_teleports(direction,peer,created_at);

CREATE INDEX federation_teleports_target ON federation_teleports(target_agent);

CREATE TABLE model_proxy_launches (
 session TEXT NOT NULL, generation TEXT NOT NULL, reference TEXT NOT NULL,
 bearer_hash TEXT NOT NULL, revoked INTEGER NOT NULL DEFAULT 0, lease TEXT NOT NULL DEFAULT '', lease_ready INTEGER NOT NULL DEFAULT 1,
 PRIMARY KEY(session,generation)) STRICT;

CREATE TABLE model_proxy_requests (
 id TEXT PRIMARY KEY, day TEXT NOT NULL, proxy TEXT NOT NULL, peer TEXT NOT NULL,
 session TEXT NOT NULL, model TEXT NOT NULL, charged_tokens INTEGER NOT NULL,
 input_tokens INTEGER NOT NULL DEFAULT 0, output_tokens INTEGER NOT NULL DEFAULT 0,
 cache_read_tokens INTEGER NOT NULL DEFAULT 0, cache_write_tokens INTEGER NOT NULL DEFAULT 0,
 status INTEGER NOT NULL DEFAULT 0, complete INTEGER NOT NULL DEFAULT 0,
 request_bytes INTEGER NOT NULL DEFAULT 0, response_bytes INTEGER NOT NULL DEFAULT 0,
 started_at INTEGER NOT NULL, duration_ms INTEGER NOT NULL DEFAULT 0, charged_micro_usd INTEGER NOT NULL DEFAULT 0, priced INTEGER NOT NULL DEFAULT 0) STRICT;

CREATE INDEX model_proxy_daily ON model_proxy_requests(day,proxy,peer,session);

CREATE INDEX model_proxy_share ON model_proxy_requests(peer,proxy,started_at);

CREATE TABLE federation_teleport_leases (
 direction TEXT NOT NULL, peer TEXT NOT NULL, offer TEXT NOT NULL,
 source_agent TEXT NOT NULL, target_agent TEXT NOT NULL DEFAULT '',
 epoch INTEGER NOT NULL, state TEXT NOT NULL, revision INTEGER NOT NULL, snapshot TEXT NOT NULL,
 PRIMARY KEY(direction,peer,offer)) STRICT;

CREATE UNIQUE INDEX federation_teleport_backup_source ON federation_teleport_leases(source_agent)
 WHERE direction='out' AND state NOT IN ('recovered','released');

CREATE INDEX federation_teleport_leases_target ON federation_teleport_leases(target_agent);

CREATE TABLE model_proxy_leases (
 id TEXT PRIMARY KEY, peer TEXT NOT NULL, request TEXT NOT NULL, kind TEXT NOT NULL,
 proxy TEXT NOT NULL, worker TEXT NOT NULL DEFAULT '', session TEXT NOT NULL DEFAULT '',
 generation TEXT NOT NULL DEFAULT '', revoked INTEGER NOT NULL DEFAULT 0,
 idle_seconds INTEGER NOT NULL, touched_at INTEGER NOT NULL,
 UNIQUE(peer,request,kind)) STRICT;

CREATE TABLE model_proxy_worker_leases (
 worker TEXT PRIMARY KEY, gateway TEXT NOT NULL, lease TEXT NOT NULL,
 request TEXT NOT NULL, kind TEXT NOT NULL, proxy TEXT NOT NULL) STRICT;

CREATE TABLE federation_identity_rotations (
 old_instance TEXT PRIMARY KEY,new_instance TEXT NOT NULL,statement TEXT NOT NULL,
 state TEXT NOT NULL CHECK(state IN ('pending','accepted','conflict','revoked','recovered')),
 received_at INTEGER NOT NULL,accept_after INTEGER NOT NULL,reason TEXT NOT NULL DEFAULT ''
) STRICT;

CREATE TABLE federation_peer_access_requests (
 id TEXT PRIMARY KEY, peer TEXT NOT NULL, slug TEXT NOT NULL, group_id INTEGER NOT NULL,
 grant_group_id INTEGER NOT NULL, grant_ttl_seconds INTEGER NOT NULL, expires_at INTEGER, http_proxy TEXT NOT NULL DEFAULT '', grant_http_proxy TEXT NOT NULL DEFAULT '', max_usd REAL NOT NULL DEFAULT 0, grant_max_usd REAL NOT NULL DEFAULT 0) STRICT;

CREATE TABLE agent_federation_presence (
 agent_id TEXT PRIMARY KEY, home_instance TEXT NOT NULL, state TEXT NOT NULL CHECK(state IN ('here','away','reserved','terminal')),
 current_instance TEXT NOT NULL, current_peer TEXT NOT NULL, predecessor_instance TEXT NOT NULL,
 departure_offer TEXT NOT NULL, arrival_offer TEXT NOT NULL, hop_count INTEGER NOT NULL, visit_epoch INTEGER NOT NULL,
 independent_clone TEXT NOT NULL DEFAULT '', arrival_rollback_json TEXT NOT NULL DEFAULT '', continuation_nonce_hash TEXT NOT NULL, transfer_json TEXT NOT NULL, departed_at INTEGER, arrived_at INTEGER, updated_at INTEGER NOT NULL
 ) STRICT;

CREATE TABLE federation_agent_locations (
 agent_id TEXT PRIMARY KEY, home_instance TEXT NOT NULL, current_instance TEXT NOT NULL,
 epoch TEXT NOT NULL, hop_count INTEGER NOT NULL, arrival_offer TEXT NOT NULL, updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE federation_mail_custody (
 sender_instance TEXT NOT NULL, envelope_id TEXT NOT NULL, agent_id TEXT NOT NULL,
 ingress_instance TEXT NOT NULL, ingress_envelope TEXT NOT NULL, payload TEXT NOT NULL,
 state TEXT NOT NULL, destination TEXT NOT NULL DEFAULT '', attempt_id TEXT NOT NULL DEFAULT '',
 next_attempt_at INTEGER NOT NULL, expires_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
 PRIMARY KEY(sender_instance,envelope_id,agent_id)
) STRICT;

CREATE TABLE federation_agent_mail_deliveries (
 agent_id TEXT NOT NULL, sender_instance TEXT NOT NULL, envelope_id TEXT NOT NULL, expires_at INTEGER NOT NULL,
 PRIMARY KEY(agent_id,sender_instance,envelope_id)
) STRICT;

CREATE TABLE federation_agent_mail_fences (
 agent_id TEXT PRIMARY KEY, token TEXT NOT NULL, offer TEXT NOT NULL DEFAULT '', expires_at INTEGER NOT NULL
) STRICT;

CREATE TABLE federation_group_identities (
 group_id INTEGER PRIMARY KEY REFERENCES agent_groups(id) ON DELETE CASCADE,
 opaque_id TEXT NOT NULL UNIQUE
) STRICT;

CREATE TABLE federation_peer_proposals (
 id TEXT PRIMARY KEY, peer TEXT NOT NULL, origin_instance TEXT NOT NULL,
 revision INTEGER NOT NULL, body TEXT NOT NULL, decision TEXT NOT NULL DEFAULT '{}', authority TEXT NOT NULL DEFAULT '{}', state TEXT NOT NULL,
 created_at INTEGER NOT NULL, deadline_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE federation_group_links (
 id TEXT PRIMARY KEY, local_group_id INTEGER NOT NULL REFERENCES agent_groups(id) ON DELETE CASCADE,
 peer TEXT NOT NULL, remote_group_id TEXT NOT NULL, remote_group_name TEXT NOT NULL,
 direction TEXT NOT NULL CHECK(direction IN ('in','out')),
 mode TEXT NOT NULL CHECK(mode IN ('members->members','owners->members')),
 local_state TEXT NOT NULL, remote_state TEXT NOT NULL, proposal_id TEXT NOT NULL,
 item_id TEXT NOT NULL, remote_state_at INTEGER, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, members_hidden INTEGER NOT NULL DEFAULT 0 CHECK(members_hidden IN (0, 1)), messaging_off INTEGER NOT NULL DEFAULT 0 CHECK(messaging_off IN (0, 1)), channels_off INTEGER NOT NULL DEFAULT 0 CHECK(channels_off IN (0, 1)), channels_told INTEGER NOT NULL DEFAULT 0 CHECK(channels_told IN (0, 1)),
 UNIQUE(proposal_id,item_id)
) STRICT;

CREATE INDEX federation_group_links_lookup ON federation_group_links(peer,remote_group_id,local_group_id,direction);

CREATE TABLE federation_proposal_item_decisions (
 proposal_id TEXT NOT NULL REFERENCES federation_peer_proposals(id) ON DELETE CASCADE,
 revision INTEGER NOT NULL, item_id TEXT NOT NULL, accepted INTEGER NOT NULL,
 applied_here INTEGER NOT NULL DEFAULT 0, applied_remote INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(proposal_id,revision,item_id)
) STRICT;

CREATE TABLE federation_proposal_events (
 id TEXT PRIMARY KEY, proposal_id TEXT NOT NULL, peer TEXT NOT NULL,
 kind TEXT NOT NULL, payload TEXT NOT NULL, expires_at INTEGER NOT NULL, queued INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE TABLE federation_link_mail (
 envelope_id TEXT PRIMARY KEY REFERENCES federation_outbox(envelope_id) ON DELETE CASCADE,
 link_id TEXT NOT NULL
) STRICT;

CREATE TABLE managed_instruction_blobs (
 digest TEXT PRIMARY KEY, content BLOB NOT NULL
) STRICT;

CREATE TABLE managed_instructions (
 scope TEXT NOT NULL, group_id INTEGER REFERENCES agent_groups(id) ON DELETE CASCADE,
 kind TEXT NOT NULL CHECK(kind IN ('skill','rule')), name TEXT NOT NULL,
 digest TEXT NOT NULL REFERENCES managed_instruction_blobs(digest),
 PRIMARY KEY(scope,kind,name),
 CHECK((scope='user' AND group_id IS NULL) OR (group_id IS NOT NULL AND scope='group:'||group_id))
) STRICT;

CREATE TABLE managed_instruction_launches (
 agent_id TEXT PRIMARY KEY, body TEXT NOT NULL, resources TEXT NOT NULL,
 root TEXT NOT NULL DEFAULT ''
) STRICT;

CREATE VIRTUAL TABLE agent_messages_fts USING fts5(
	subject, body, content='agent_messages', content_rowid='id',
	tokenize='unicode61 remove_diacritics 2');

CREATE TABLE 'agent_messages_fts_data'(id INTEGER PRIMARY KEY, block BLOB);

CREATE TABLE 'agent_messages_fts_idx'(segid, term, pgno, PRIMARY KEY(segid, term)) WITHOUT ROWID;

CREATE TABLE 'agent_messages_fts_docsize'(id INTEGER PRIMARY KEY, sz BLOB);

CREATE TABLE 'agent_messages_fts_config'(k PRIMARY KEY, v) WITHOUT ROWID;

CREATE TABLE spend_alerts (
 period TEXT NOT NULL,
 period_start TEXT NOT NULL,
 threshold INTEGER NOT NULL,
 PRIMARY KEY (period, period_start, threshold)
 );

CREATE TABLE saved_prompts (
 name TEXT PRIMARY KEY NOT NULL,
 body TEXT NOT NULL
 );

CREATE TABLE process_agent_dispatches (
	run_id         TEXT NOT NULL REFERENCES process_runs(id) ON DELETE CASCADE,
	command_id     TEXT NOT NULL CHECK(length(CAST(command_id AS BLOB)) BETWEEN 1 AND 1024),
	node_id        TEXT NOT NULL CHECK(length(CAST(node_id AS BLOB)) BETWEEN 1 AND 512),
	attempt        INTEGER NOT NULL CHECK(attempt >= 1),
	state          TEXT NOT NULL CHECK(state IN ('pending', 'needs_performer', 'delivered', 'reported', 'closed')),
	agent_id       TEXT NOT NULL DEFAULT '',
	resolution     TEXT NOT NULL DEFAULT '',
	wait_reason    TEXT NOT NULL DEFAULT '',
	message_id     INTEGER NOT NULL DEFAULT 0,
	deliveries     INTEGER NOT NULL DEFAULT 0,
	report_outcome TEXT NOT NULL DEFAULT '',
	report_note    TEXT NOT NULL DEFAULT '',
	created_at     INTEGER NOT NULL,
	updated_at     INTEGER NOT NULL,
	delivered_at   INTEGER,
	reported_at    INTEGER, report_verdict TEXT NOT NULL DEFAULT ''
			CHECK(length(CAST(report_verdict AS BLOB)) <= 256), report_outputs TEXT NOT NULL DEFAULT ''
			CHECK(length(CAST(report_outputs AS BLOB)) <= 65536), spawn_lifetime TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (run_id, command_id)
) STRICT;

CREATE INDEX idx_process_agent_dispatches_agent
	ON process_agent_dispatches(agent_id, state);

CREATE INDEX idx_process_agent_dispatches_open
	ON process_agent_dispatches(state) WHERE state IN ('pending', 'needs_performer', 'delivered', 'reported');

CREATE TABLE process_template_listing (
	template_id TEXT PRIMARY KEY CHECK(length(CAST(template_id AS BLOB)) <= 256),
	listed      INTEGER NOT NULL CHECK(listed IN (0, 1)),
	updated_at  INTEGER NOT NULL
) STRICT;

CREATE TABLE process_group_pins (
	group_id    INTEGER NOT NULL REFERENCES agent_groups(id) ON DELETE CASCADE,
	template_id TEXT NOT NULL CHECK(length(CAST(template_id AS BLOB)) <= 256),
	position    INTEGER NOT NULL,
	pinned_at   INTEGER NOT NULL,
	PRIMARY KEY (group_id, template_id)
) STRICT;

CREATE INDEX idx_process_group_pins_template ON process_group_pins(template_id);

CREATE TABLE queued_spawns (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	group_name TEXT NOT NULL,
	draft      TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE conv_cost_inheritance (
		conv_id         TEXT PRIMARY KEY,
		inherited_until INTEGER NOT NULL
	);

CREATE TABLE cost_ignored_convs (
		conv_id    TEXT PRIMARY KEY,
		ignored_at INTEGER NOT NULL
	, reason TEXT NOT NULL DEFAULT '') STRICT;

CREATE TABLE agent_claude_subscriptions (
			agent_id   TEXT PRIMARY KEY,
			peer       TEXT NOT NULL,
			created_at INTEGER NOT NULL
		) STRICT;

CREATE TABLE usage_profiles (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			name       TEXT NOT NULL UNIQUE COLLATE NOCASE,
			descr      TEXT NOT NULL DEFAULT '',
			rules      TEXT NOT NULL DEFAULT '[]',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		) STRICT;

CREATE TABLE usage_limits (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			scope      TEXT NOT NULL CHECK (scope IN ('global', 'group')),
			group_id   INTEGER REFERENCES agent_groups(id) ON DELETE CASCADE,
			rule       TEXT NOT NULL,
			enabled    INTEGER NOT NULL DEFAULT 1,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			CHECK ((scope = 'global') = (group_id IS NULL))
		) STRICT;

CREATE INDEX idx_usage_limits_group ON usage_limits(group_id);

CREATE TABLE usage_agent_overrides (
			agent_id     TEXT PRIMARY KEY REFERENCES agents(agent_id) ON DELETE CASCADE,
			exempt       INTEGER NOT NULL DEFAULT 0,
			snooze_until INTEGER NOT NULL DEFAULT 0,
			updated_at   INTEGER NOT NULL
		) STRICT;

CREATE TABLE usage_budget_extensions (
			agent_id   TEXT NOT NULL REFERENCES agents(agent_id) ON DELETE CASCADE,
			rule_key   TEXT NOT NULL,
			extra      REAL NOT NULL,
			updated_at INTEGER NOT NULL,
			PRIMARY KEY (agent_id, rule_key)
		) STRICT;

CREATE TABLE usage_rule_firings (
			rule_key   TEXT NOT NULL,
			subject    TEXT NOT NULL,
			period_key TEXT NOT NULL,
			step_key   TEXT NOT NULL,
			action     TEXT NOT NULL,
			rule_name  TEXT NOT NULL DEFAULT '',
			value      REAL NOT NULL,
			budget     REAL NOT NULL,
			dry_run    INTEGER NOT NULL DEFAULT 0,
			fired_at   INTEGER NOT NULL,
			PRIMARY KEY (rule_key, subject, period_key, step_key)
		) STRICT;

CREATE INDEX idx_usage_rule_firings_fired ON usage_rule_firings(fired_at);

CREATE TABLE usage_fleet_limits (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    target       TEXT NOT NULL,
    include_self INTEGER NOT NULL DEFAULT 1,
    rule         TEXT NOT NULL,
    enabled      INTEGER NOT NULL DEFAULT 1,
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL
) STRICT;

CREATE TABLE "usage_profile_assignments" (
			scope      TEXT NOT NULL CHECK (scope IN ('global', 'group', 'agent', 'spawn_profile', 'template')),
			scope_id   TEXT NOT NULL DEFAULT '',
			profile_id INTEGER NOT NULL REFERENCES usage_profiles(id) ON DELETE CASCADE,
			source     TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			PRIMARY KEY (scope, scope_id, profile_id)
		) STRICT;

CREATE INDEX idx_usage_profile_assignments_profile
			ON usage_profile_assignments(profile_id);

CREATE TABLE "session_cost_daily" (
				session_id       TEXT NOT NULL,
				day              TEXT NOT NULL,
				conv_id          TEXT NOT NULL DEFAULT '',
				cost_usd         REAL NOT NULL DEFAULT 0,
				updated_at       INTEGER,
				virtual_cost_usd REAL NOT NULL DEFAULT 0,
				model            TEXT NOT NULL DEFAULT '',
				agent_id         TEXT NOT NULL DEFAULT '',
				harness          TEXT NOT NULL DEFAULT 'claude', input_tokens INTEGER NOT NULL DEFAULT 0, output_tokens INTEGER NOT NULL DEFAULT 0, calls INTEGER NOT NULL DEFAULT 0, cache_read_tokens INTEGER NOT NULL DEFAULT 0, cache_write_tokens INTEGER NOT NULL DEFAULT 0,
				PRIMARY KEY (session_id, conv_id, day)
			) STRICT;

CREATE INDEX idx_session_cost_daily_day ON session_cost_daily(day);

CREATE INDEX idx_session_cost_daily_walk
				ON session_cost_daily(
					COALESCE(NULLIF(conv_id, ''), session_id), day, updated_at, session_id
				);

CREATE TRIGGER cost_opening_stale_insert AFTER INSERT ON session_cost_daily
			WHEN NEW.day < (SELECT day FROM cost_opening_meta)
			BEGIN UPDATE cost_opening_meta SET stale = 1; END;

CREATE TRIGGER cost_opening_stale_delete AFTER DELETE ON session_cost_daily
			WHEN OLD.day < (SELECT day FROM cost_opening_meta)
			BEGIN UPDATE cost_opening_meta SET stale = 1; END;

CREATE TRIGGER cost_opening_stale_update AFTER UPDATE ON session_cost_daily
				WHEN (OLD.day < (SELECT day FROM cost_opening_meta) OR NEW.day < (SELECT day FROM cost_opening_meta))
				 AND (OLD.session_id IS NOT NEW.session_id OR OLD.conv_id IS NOT NEW.conv_id OR OLD.day IS NOT NEW.day
				  OR OLD.cost_usd IS NOT NEW.cost_usd OR OLD.virtual_cost_usd IS NOT NEW.virtual_cost_usd
				  OR OLD.input_tokens IS NOT NEW.input_tokens OR OLD.output_tokens IS NOT NEW.output_tokens OR OLD.calls IS NOT NEW.calls
				  OR OLD.cache_read_tokens IS NOT NEW.cache_read_tokens OR OLD.cache_write_tokens IS NOT NEW.cache_write_tokens
				  OR OLD.updated_at IS NOT NEW.updated_at OR OLD.model IS NOT NEW.model OR OLD.harness IS NOT NEW.harness)
				BEGIN UPDATE cost_opening_meta SET stale = 1; END;

CREATE TABLE agent_retained_group_permissions (
			agent_id    TEXT NOT NULL,
			group_id    INTEGER NOT NULL REFERENCES agent_groups(id) ON DELETE CASCADE,
			retained_at INTEGER NOT NULL,
			retained_by TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (agent_id, group_id)
		) STRICT;

CREATE INDEX idx_agent_retained_group_permissions_group
			ON agent_retained_group_permissions(group_id);

CREATE TABLE agent_host_routes (
 id TEXT PRIMARY KEY,
 publisher_agent_id TEXT NOT NULL REFERENCES agents(agent_id) ON DELETE CASCADE,
 publisher_conv_id TEXT NOT NULL,
 publisher_launch_generation TEXT NOT NULL,
 name TEXT NOT NULL,
 transport TEXT NOT NULL,
 target TEXT NOT NULL,
 state TEXT NOT NULL CHECK(state IN ('ready','withdrawn','publisher-lost')),
 created_at INTEGER NOT NULL,
 withdrawn_at INTEGER,
 withdraw_reason TEXT NOT NULL DEFAULT '',
 UNIQUE(publisher_agent_id, name)
) STRICT;

CREATE INDEX idx_agent_host_routes_publisher ON agent_host_routes(publisher_conv_id, state);

CREATE TABLE "collab_drawing_boards" (
 id TEXT PRIMARY KEY,
 title TEXT NOT NULL,
 version INTEGER NOT NULL DEFAULT 0,
 created_at INTEGER NOT NULL,
 updated_at INTEGER NOT NULL,
 updated_by TEXT NOT NULL DEFAULT '',
 snapshot_version INTEGER,
 snapshot_at INTEGER
, group_id INTEGER REFERENCES agent_groups(id) ON DELETE SET NULL) STRICT;

CREATE INDEX idx_collab_drawing_boards_group ON collab_drawing_boards(group_id);

CREATE TABLE "collab_drawing_board_elements" (
 drawing_board_id TEXT NOT NULL REFERENCES "collab_drawing_boards"(id) ON DELETE CASCADE,
 element_id TEXT NOT NULL,
 element_version INTEGER NOT NULL,
 nonce INTEGER NOT NULL,
 server_version INTEGER NOT NULL,
 is_deleted INTEGER NOT NULL DEFAULT 0,
 body TEXT NOT NULL,
 PRIMARY KEY(drawing_board_id, element_id)
) STRICT;

CREATE INDEX idx_collab_drawing_board_elements_server_version ON collab_drawing_board_elements(drawing_board_id, server_version);

CREATE TABLE "collab_drawing_board_participants" (
 drawing_board_id TEXT NOT NULL REFERENCES "collab_drawing_boards"(id) ON DELETE CASCADE,
 agent_id TEXT NOT NULL REFERENCES agents(agent_id) ON DELETE CASCADE,
 added_at INTEGER NOT NULL,
 PRIMARY KEY(drawing_board_id, agent_id)
) STRICT;

CREATE INDEX idx_collab_drawing_board_participants_agent ON collab_drawing_board_participants(agent_id);

CREATE TABLE "collab_drawing_board_history" (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 drawing_board_id TEXT NOT NULL REFERENCES "collab_drawing_boards"(id) ON DELETE CASCADE,
 actor TEXT NOT NULL,
 stack TEXT NOT NULL CHECK (stack IN ('undo', 'redo')),
 body TEXT NOT NULL
) STRICT;

CREATE INDEX idx_collab_drawing_board_history_stack ON collab_drawing_board_history(drawing_board_id, actor, stack, id);

CREATE TABLE "collab_drawing_board_sessions" (
 drawing_board_id TEXT NOT NULL REFERENCES "collab_drawing_boards"(id) ON DELETE CASCADE,
 agent_id TEXT NOT NULL REFERENCES agents(agent_id) ON DELETE CASCADE,
 started_at INTEGER NOT NULL,
 last_active_at INTEGER NOT NULL,
 PRIMARY KEY(drawing_board_id, agent_id)
) STRICT;

CREATE INDEX idx_collab_drawing_board_sessions_agent ON collab_drawing_board_sessions(agent_id);

CREATE TABLE dashboard_marks (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 agent_id TEXT NOT NULL,
 agent_name TEXT NOT NULL DEFAULT '',
 kind TEXT NOT NULL,
 spec TEXT NOT NULL,
 tip TEXT NOT NULL DEFAULT '',
 state TEXT NOT NULL,
 ended_by TEXT NOT NULL DEFAULT '',
 reply TEXT NOT NULL DEFAULT '',
 replied_at INTEGER,
 created_at INTEGER NOT NULL,
 expires_at INTEGER NOT NULL,
 ended_at INTEGER
) STRICT;

CREATE INDEX idx_dashboard_marks_state ON dashboard_marks(state, id);

CREATE TABLE dashboard_captures (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 agent_id TEXT NOT NULL,
 agent_name TEXT NOT NULL DEFAULT '',
 label TEXT NOT NULL DEFAULT '',
 context TEXT NOT NULL DEFAULT '',
 size INTEGER NOT NULL,
 created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE steward_carried_permissions (
 slug TEXT PRIMARY KEY,
 effect TEXT NOT NULL CHECK(effect IN ('grant', 'deny')),
 scope_json TEXT NOT NULL DEFAULT '',
 granted_by TEXT NOT NULL,
 granted_at INTEGER NOT NULL
, grant_rule TEXT NOT NULL DEFAULT '') STRICT;

CREATE TABLE steward_carried_sudo (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 slug TEXT NOT NULL,
 scope_json TEXT NOT NULL DEFAULT '',
 granted_at INTEGER NOT NULL,
 expires_at INTEGER NOT NULL,
 granted_by TEXT NOT NULL,
 reason TEXT NOT NULL DEFAULT '',
 revoked_at INTEGER
, uses_limit INTEGER NOT NULL DEFAULT 0, uses_left INTEGER NOT NULL DEFAULT 0) STRICT;

CREATE TABLE conv_loss_reports (
		conv_id TEXT PRIMARY KEY,
		report  TEXT NOT NULL
	);

CREATE TABLE cost_opening_meta (
			id         INTEGER PRIMARY KEY CHECK (id = 1),
			day        TEXT    NOT NULL,
			stale      INTEGER NOT NULL,
			generation INTEGER NOT NULL
		);

CREATE TABLE cost_opening_convs (
			walk_key TEXT PRIMARY KEY,
			state    TEXT NOT NULL
		) WITHOUT ROWID;

CREATE TABLE cost_opening_sessions (
			session_id TEXT PRIMARY KEY,
			state      TEXT NOT NULL
		) WITHOUT ROWID;

CREATE TABLE cost_opening_spend (
			conv_id        TEXT PRIMARY KEY,
			first_real_day TEXT NOT NULL,
			first_any_day  TEXT NOT NULL
		) WITHOUT ROWID;

CREATE TABLE steward_offered_permissions (
		agent_id TEXT NOT NULL,
		slug     TEXT NOT NULL,
		PRIMARY KEY (agent_id, slug)
	) STRICT;

CREATE TABLE steward_roster (
		agent_id TEXT NOT NULL PRIMARY KEY,
		seat     TEXT NOT NULL CHECK (seat IN ('active', 'standby')),
		since    INTEGER NOT NULL,
		set_by   TEXT NOT NULL
	) STRICT;

CREATE UNIQUE INDEX steward_roster_one_active
		ON steward_roster (seat) WHERE seat = 'active';

CREATE TRIGGER chat_steward_seated AFTER INSERT ON steward_roster WHEN NEW.seat = 'active' BEGIN
	UPDATE chat_channels SET version = version + 1, members_version = members_version + 1 WHERE id IN (SELECT channel_id FROM chat_members WHERE participant = 'steward');
END;

CREATE TRIGGER chat_steward_left AFTER DELETE ON steward_roster WHEN OLD.seat = 'active' BEGIN
	UPDATE chat_channels SET version = version + 1, members_version = members_version + 1 WHERE id IN (SELECT channel_id FROM chat_members WHERE participant = 'steward');
END;

CREATE TRIGGER chat_steward_moved AFTER UPDATE OF seat ON steward_roster WHEN NEW.seat <> OLD.seat BEGIN
	UPDATE chat_channels SET version = version + 1, members_version = members_version + 1 WHERE id IN (SELECT channel_id FROM chat_members WHERE participant = 'steward');
END;

CREATE TABLE external_stewards (
		agent_id   TEXT NOT NULL PRIMARY KEY REFERENCES agents(agent_id) ON DELETE CASCADE,
		name       TEXT NOT NULL UNIQUE,
		created_at INTEGER NOT NULL,
		created_by TEXT NOT NULL
	) STRICT;

CREATE TABLE external_steward_credentials (
		token_id     TEXT NOT NULL PRIMARY KEY,
		agent_id     TEXT NOT NULL REFERENCES external_stewards(agent_id) ON DELETE CASCADE,
		token_hash   BLOB NOT NULL,
		created_at   INTEGER NOT NULL,
		created_by   TEXT NOT NULL,
		expires_at   INTEGER NOT NULL,
		revoked_at   INTEGER,
		last_used_at INTEGER
	) STRICT;

CREATE INDEX idx_external_steward_credentials_agent
		ON external_steward_credentials (agent_id);

CREATE TABLE spawn_queue (
		id               INTEGER PRIMARY KEY AUTOINCREMENT,
		group_id         INTEGER NOT NULL,
		name             TEXT NOT NULL DEFAULT '',
		requester_kind   TEXT NOT NULL,
		requester_agent  TEXT NOT NULL DEFAULT '',
		requester_name   TEXT NOT NULL DEFAULT '',
		requester_member INTEGER NOT NULL DEFAULT 0,
		request_body     TEXT,
		proof_dirs       TEXT NOT NULL DEFAULT '',
		state            TEXT NOT NULL,
		reason           TEXT NOT NULL DEFAULT '',
		reserved_agent   TEXT NOT NULL DEFAULT '',
		created_at       INTEGER NOT NULL,
		updated_at       INTEGER NOT NULL
	, fed_request_id INTEGER NOT NULL DEFAULT 0, requester_peer TEXT NOT NULL DEFAULT '') STRICT;

CREATE INDEX idx_spawn_queue_state ON spawn_queue (state, id);

CREATE TABLE group_resource_locks (
		kind        TEXT NOT NULL,
		resource_id TEXT NOT NULL,
		locked_at   INTEGER NOT NULL,
		PRIMARY KEY (kind, resource_id)
	) STRICT;

CREATE TABLE relaunch_policy (
			scope      TEXT NOT NULL CHECK(length(scope) BETWEEN 1 AND 64),
			field      TEXT NOT NULL CHECK(length(field) BETWEEN 1 AND 64),
			mode       TEXT NOT NULL CHECK(length(mode) BETWEEN 1 AND 64),
			updated_at INTEGER NOT NULL,
			updated_by TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (scope, field)
		) STRICT;

CREATE TABLE group_pages (
			id            TEXT PRIMARY KEY,
			group_id      INTEGER NOT NULL REFERENCES agent_groups(id) ON DELETE CASCADE,
			owner         TEXT NOT NULL,
			name          TEXT NOT NULL,
			title         TEXT NOT NULL DEFAULT '',
			kind          TEXT NOT NULL,
			target        TEXT NOT NULL DEFAULT '',
			path          TEXT NOT NULL DEFAULT '',
			worktree      TEXT NOT NULL DEFAULT '',
			port          INTEGER NOT NULL DEFAULT 0,
			agents_locked INTEGER NOT NULL DEFAULT 0,
			state         TEXT NOT NULL CHECK(state IN ('open','closed')),
			closed_reason TEXT NOT NULL DEFAULT '',
			created_at    INTEGER NOT NULL,
			updated_at    INTEGER NOT NULL,
			closed_at     INTEGER, title_by_operator INTEGER NOT NULL DEFAULT 0,
			UNIQUE (group_id, owner, name)
		) STRICT;

CREATE INDEX idx_group_pages_group ON group_pages(group_id, state);

CREATE TABLE group_page_marks (
			page_id TEXT NOT NULL REFERENCES group_pages(id) ON DELETE CASCADE,
			seq     INTEGER NOT NULL,
			batch   TEXT NOT NULL,
			PRIMARY KEY (page_id, seq)
		) STRICT;

CREATE TABLE group_page_patches (
			page_id   TEXT PRIMARY KEY REFERENCES group_pages(id) ON DELETE CASCADE,
			mark_seq  INTEGER NOT NULL DEFAULT 0,
			patch_seq INTEGER NOT NULL DEFAULT 0,
			patches   TEXT NOT NULL DEFAULT '[]'
		) STRICT;

CREATE TABLE federation_peer_agent_views (
			peer TEXT PRIMARY KEY,
			policy TEXT NOT NULL CHECK (policy IN ('allow','deny')),
			updated_at INTEGER NOT NULL
		) STRICT;

CREATE TABLE sandbox_profile_peer_owners (
			profile_id INTEGER PRIMARY KEY REFERENCES sandbox_profiles(id) ON DELETE CASCADE,
			peer       TEXT NOT NULL
		);

CREATE TABLE group_task_deps (
			task_id    TEXT NOT NULL REFERENCES group_tasks(id) ON DELETE CASCADE,
			depends_on TEXT NOT NULL REFERENCES group_tasks(id) ON DELETE CASCADE,
			PRIMARY KEY (task_id, depends_on),
			CHECK (task_id <> depends_on)
		) STRICT;

CREATE INDEX idx_group_task_deps_on ON group_task_deps(depends_on);

CREATE TABLE group_task_events (
			id      INTEGER PRIMARY KEY AUTOINCREMENT,
			task_id TEXT NOT NULL REFERENCES group_tasks(id) ON DELETE CASCADE,
			at      INTEGER NOT NULL,
			actor   TEXT NOT NULL,
			kind    TEXT NOT NULL,
			detail  TEXT NOT NULL DEFAULT ''
		, body TEXT NOT NULL DEFAULT '', comment_kind TEXT NOT NULL DEFAULT '', client_key TEXT, comment_id INTEGER, edited_at INTEGER, deleted_at INTEGER, changes TEXT NOT NULL DEFAULT '') STRICT;

CREATE INDEX idx_group_task_events_task ON group_task_events(task_id, id);

CREATE UNIQUE INDEX idx_group_task_events_key ON group_task_events(task_id, actor, client_key)
			WHERE client_key IS NOT NULL;

CREATE INDEX idx_group_task_events_kind ON group_task_events(task_id, kind);

CREATE TABLE group_taskboard_locks (
			group_id   INTEGER PRIMARY KEY REFERENCES agent_groups(id) ON DELETE CASCADE,
			writers    TEXT NOT NULL DEFAULT '[]',
			set_by     TEXT NOT NULL,
			updated_at INTEGER NOT NULL
		) STRICT;

CREATE TABLE group_task_attachments (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			task_id      TEXT NOT NULL REFERENCES group_tasks(id) ON DELETE CASCADE,
			name         TEXT NOT NULL,
			sha256       TEXT NOT NULL,
			size_bytes   INTEGER NOT NULL,
			content_type TEXT NOT NULL,
			added_by     TEXT NOT NULL,
			added_at     INTEGER NOT NULL
		, comment_id INTEGER REFERENCES group_task_events(id) ON DELETE CASCADE, drawing TEXT) STRICT;

CREATE UNIQUE INDEX idx_group_task_attachments_name ON group_task_attachments(task_id, name COLLATE NOCASE);

CREATE INDEX idx_group_task_attachments_sha ON group_task_attachments(sha256);

CREATE INDEX idx_group_task_attachments_comment ON group_task_attachments(comment_id)
			WHERE comment_id IS NOT NULL;

CREATE TABLE group_task_columns (
			group_id   INTEGER NOT NULL REFERENCES agent_groups(id) ON DELETE CASCADE,
			slug       TEXT NOT NULL,
			label      TEXT NOT NULL,
			position   INTEGER NOT NULL,
			created_by TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			PRIMARY KEY (group_id, slug)
		) STRICT;

CREATE TRIGGER group_task_columns_removed_state
			AFTER DELETE ON group_task_columns
			BEGIN DELETE FROM group_task_column_states WHERE group_id = OLD.group_id AND slug = OLD.slug; END;

CREATE TRIGGER group_task_columns_removed
			AFTER DELETE ON group_task_columns
			BEGIN UPDATE group_tasks SET column_slug = '' WHERE group_id = OLD.group_id AND column_slug = OLD.slug; END;

CREATE TRIGGER group_task_columns_removed_queue
			AFTER DELETE ON group_task_columns
			BEGIN UPDATE group_tasks SET queued_for = '', queued_at = NULL WHERE group_id = OLD.group_id AND queued_for = OLD.slug; END;

CREATE TABLE federation_peer_questions (
			peer       TEXT NOT NULL,
			task       TEXT NOT NULL,
			agent      TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL,
			PRIMARY KEY (peer, task, agent)
		) STRICT;

CREATE TABLE group_task_questions (
			id              INTEGER PRIMARY KEY,
			task_id         TEXT NOT NULL REFERENCES group_tasks(id) ON DELETE CASCADE,
			n               INTEGER NOT NULL,
			event_id        INTEGER NOT NULL,
			title           TEXT NOT NULL,
			spec            TEXT NOT NULL,
			asked_by        TEXT NOT NULL,
			asked_via       TEXT NOT NULL DEFAULT '',
			asked_at        INTEGER NOT NULL,
			state           TEXT NOT NULL DEFAULT 'open',
			blocks          INTEGER NOT NULL DEFAULT 0,
			answer          TEXT NOT NULL DEFAULT '',
			answer_event_id INTEGER,
			closed_at       INTEGER, source TEXT NOT NULL DEFAULT '',
			UNIQUE (task_id, n)
		) STRICT;

CREATE INDEX idx_group_task_questions_open ON group_task_questions(task_id) WHERE state = 'open';

CREATE UNIQUE INDEX idx_group_task_questions_source ON group_task_questions(source) WHERE source <> '';

CREATE TABLE group_task_column_states (
			group_id INTEGER NOT NULL REFERENCES agent_groups(id) ON DELETE CASCADE,
			slug     TEXT NOT NULL,
			state    TEXT NOT NULL CHECK (state IN ('hidden', 'cordoned')),
			PRIMARY KEY (group_id, slug)
		) STRICT;

CREATE TABLE group_taskboard_options (
			group_id   INTEGER PRIMARY KEY REFERENCES agent_groups(id) ON DELETE CASCADE,
			options    TEXT NOT NULL DEFAULT '{}',
			version    INTEGER NOT NULL DEFAULT 0,
			updated_by TEXT NOT NULL DEFAULT '',
			updated_at INTEGER NOT NULL
		) STRICT;

CREATE TABLE "group_tasks" (
			id           TEXT PRIMARY KEY,
			group_id     INTEGER NOT NULL REFERENCES agent_groups(id) ON DELETE CASCADE,
			title        TEXT NOT NULL,
			body         TEXT NOT NULL DEFAULT '',
			stage        TEXT NOT NULL CHECK(stage IN ('backlog','idea','next')),
			status       TEXT NOT NULL CHECK(status IN ('open','blocked','done','dropped')),
			rank         TEXT NOT NULL,
			block_reason TEXT NOT NULL DEFAULT '',
			ref_kind     TEXT NOT NULL DEFAULT '' CHECK(ref_kind IN ('','awb','linear','github','url')),
			ref_url      TEXT NOT NULL DEFAULT '',
			ref_label    TEXT NOT NULL DEFAULT '',
			assignee_id  TEXT REFERENCES agents(agent_id) ON DELETE SET NULL,
			assigned_by  TEXT NOT NULL DEFAULT '',
			assigned_at  INTEGER,
			outcome      TEXT NOT NULL DEFAULT '' CHECK(outcome IN ('','succeeded','failed')),
			outcome_note TEXT NOT NULL DEFAULT '',
			failures     INTEGER NOT NULL DEFAULT 0,
			created_by   TEXT NOT NULL,
			created_at   INTEGER NOT NULL,
			updated_at   INTEGER NOT NULL,
			closed_at    INTEGER,
			archived_at  INTEGER
		, assignee_kind TEXT NOT NULL DEFAULT '' CHECK(assignee_kind IN ('','operator')), operator_request TEXT NOT NULL DEFAULT '', blocked_on TEXT NOT NULL DEFAULT '', started_at INTEGER, column_slug TEXT NOT NULL DEFAULT '', more_refs TEXT NOT NULL DEFAULT '', kind TEXT NOT NULL DEFAULT '' CHECK(kind IN ('','epic')), parent_id TEXT REFERENCES group_tasks(id) ON DELETE SET NULL, close_suggested_at INTEGER, close_nudged INTEGER NOT NULL DEFAULT 0, queued_for TEXT NOT NULL DEFAULT '', queued_at INTEGER) STRICT;

CREATE INDEX idx_group_tasks_group ON group_tasks(group_id, status, stage, rank);

CREATE INDEX idx_group_tasks_closed ON group_tasks(closed_at) WHERE closed_at IS NOT NULL;

CREATE INDEX idx_group_tasks_assignee ON group_tasks(assignee_id) WHERE assignee_id IS NOT NULL;

CREATE INDEX idx_group_tasks_blocked_on ON group_tasks(blocked_on) WHERE blocked_on <> '';

CREATE INDEX idx_group_tasks_status ON group_tasks(status, group_id);

CREATE INDEX idx_group_tasks_history ON group_tasks(group_id, closed_at)
			WHERE archived_at IS NULL AND status IN ('done','dropped');

CREATE INDEX idx_group_tasks_parent ON group_tasks(parent_id) WHERE parent_id IS NOT NULL;

CREATE INDEX idx_group_tasks_queued ON group_tasks(group_id, queued_at) WHERE queued_for <> '';

CREATE TRIGGER group_tasks_column_clear
			AFTER UPDATE OF stage, status, group_id ON group_tasks
			WHEN NEW.column_slug <> '' AND (NEW.stage <> 'next' OR NEW.status NOT IN ('open','blocked')
				OR NOT EXISTS (SELECT 1 FROM group_task_columns c WHERE c.group_id = NEW.group_id AND c.slug = NEW.column_slug))
			BEGIN UPDATE group_tasks SET column_slug = '' WHERE id = NEW.id; END;

CREATE TRIGGER group_task_questions_close
			AFTER UPDATE OF status ON group_tasks
			WHEN NEW.status IN ('done','dropped') AND OLD.status IN ('open','blocked')
			BEGIN
				UPDATE group_task_questions SET state = 'closed', closed_at = COALESCE(NEW.closed_at, NEW.updated_at)
					WHERE task_id = NEW.id AND state = 'open';
			END;

CREATE TRIGGER group_tasks_column_cordoned_on_move
			AFTER UPDATE OF group_id ON group_tasks
			WHEN NEW.column_slug <> '' AND OLD.group_id <> NEW.group_id AND EXISTS (SELECT 1 FROM group_task_column_states s
				WHERE s.group_id = NEW.group_id AND s.slug = NEW.column_slug AND s.state = 'cordoned')
			BEGIN UPDATE group_tasks SET column_slug = '' WHERE id = NEW.id; END;

CREATE TRIGGER group_tasks_queued_clear
			AFTER UPDATE OF status, group_id, assignee_id, assignee_kind, started_at, column_slug, stage ON group_tasks
			WHEN NEW.queued_for <> '' AND (
				NEW.status NOT IN ('open','blocked')
				OR NEW.group_id <> OLD.group_id
				OR NEW.assignee_id IS NOT OLD.assignee_id
				OR NEW.assignee_kind <> OLD.assignee_kind
				OR NEW.column_slug <> OLD.column_slug
				OR NEW.stage IN ('idea','backlog')
				OR (NEW.started_at IS NOT NULL) <> (OLD.started_at IS NOT NULL))
			BEGIN UPDATE group_tasks SET queued_for = '', queued_at = NULL WHERE id = NEW.id; END;

CREATE TRIGGER group_tasks_backlog_unstarted
			AFTER UPDATE OF stage, started_at ON group_tasks
			WHEN NEW.stage = 'backlog' AND NEW.started_at IS NOT NULL
			BEGIN UPDATE group_tasks SET started_at = NULL WHERE id = NEW.id; END;

CREATE TABLE group_task_process (
		task_id TEXT PRIMARY KEY REFERENCES group_tasks(id) ON DELETE CASCADE,
		process TEXT NOT NULL CHECK(length(CAST(process AS BLOB)) BETWEEN 1 AND 128)
	);

CREATE TABLE process_run_overseers (
			run_id   TEXT PRIMARY KEY REFERENCES process_runs(id) ON DELETE CASCADE
			             CHECK(length(CAST(run_id AS BLOB)) BETWEEN 1 AND 128),
			overseer TEXT NOT NULL
			             CHECK(length(CAST(overseer AS BLOB)) BETWEEN 1 AND 256),
			set_by   TEXT NOT NULL DEFAULT ''
			             CHECK(length(CAST(set_by AS BLOB)) <= 256),
			set_at   INTEGER NOT NULL
		) STRICT;

CREATE TABLE process_run_concerns (
			id               INTEGER PRIMARY KEY AUTOINCREMENT,
			run_id           TEXT NOT NULL REFERENCES process_runs(id) ON DELETE CASCADE
			                     CHECK(length(CAST(run_id AS BLOB)) BETWEEN 1 AND 128),
			node_id          TEXT NOT NULL DEFAULT ''
			                     CHECK(length(CAST(node_id AS BLOB)) <= 256),
			source           TEXT NOT NULL CHECK(source IN ('agent', 'operator', 'engine')),
			signal           TEXT NOT NULL DEFAULT ''
			                     CHECK(length(CAST(signal AS BLOB)) <= 64),
			raised_by        TEXT NOT NULL
			                     CHECK(length(CAST(raised_by AS BLOB)) BETWEEN 1 AND 256),
			reason           TEXT NOT NULL
			                     CHECK(length(CAST(reason AS BLOB)) BETWEEN 1 AND 4096),
			state            TEXT NOT NULL CHECK(state IN ('open', 'resolved')),
			level            TEXT NOT NULL CHECK(level IN ('overseer', 'escalation', 'operator')),
			holder           TEXT NOT NULL DEFAULT ''
			                     CHECK(length(CAST(holder AS BLOB)) <= 256),
			answer_by        INTEGER,
			human_message_id INTEGER NOT NULL DEFAULT 0,
			resolution       TEXT NOT NULL DEFAULT ''
			                     CHECK(length(CAST(resolution AS BLOB)) <= 64),
			resolved_by      TEXT NOT NULL DEFAULT ''
			                     CHECK(length(CAST(resolved_by AS BLOB)) <= 256),
			note             TEXT NOT NULL DEFAULT ''
			                     CHECK(length(CAST(note AS BLOB)) <= 4096),
			created_at       INTEGER NOT NULL,
			updated_at       INTEGER NOT NULL,
			resolved_at      INTEGER
		) STRICT;

CREATE INDEX idx_process_run_concerns_run
			ON process_run_concerns(run_id, id);

CREATE INDEX idx_process_run_concerns_due
			ON process_run_concerns(answer_by)
			WHERE state = 'open' AND answer_by IS NOT NULL;

CREATE INDEX idx_process_run_concerns_message
			ON process_run_concerns(human_message_id)
			WHERE human_message_id != 0;

CREATE TABLE process_run_amendments (
			id                 INTEGER PRIMARY KEY AUTOINCREMENT,
			run_id             TEXT NOT NULL REFERENCES process_runs(id) ON DELETE CASCADE
			                       CHECK(length(CAST(run_id AS BLOB)) BETWEEN 1 AND 128),
			state              TEXT NOT NULL CHECK(state IN ('proposed', 'applied', 'rejected', 'stale')),
			proposed_by        TEXT NOT NULL
			                       CHECK(length(CAST(proposed_by AS BLOB)) BETWEEN 1 AND 256),
			note               TEXT NOT NULL DEFAULT ''
			                       CHECK(length(CAST(note AS BLOB)) <= 4096),
			base_state_version INTEGER NOT NULL,
			template_json      TEXT NOT NULL,
			summary_json       TEXT NOT NULL DEFAULT '{}',
			human_message_id   INTEGER NOT NULL DEFAULT 0,
			decided_by         TEXT NOT NULL DEFAULT ''
			                       CHECK(length(CAST(decided_by AS BLOB)) <= 256),
			decision_note      TEXT NOT NULL DEFAULT ''
			                       CHECK(length(CAST(decision_note AS BLOB)) <= 4096),
			saved_template_ref TEXT NOT NULL DEFAULT ''
			                       CHECK(length(CAST(saved_template_ref AS BLOB)) <= 512),
			created_at         INTEGER NOT NULL,
			decided_at         INTEGER
		) STRICT;

CREATE INDEX idx_process_run_amendments_run
			ON process_run_amendments(run_id, id);

CREATE INDEX idx_process_run_amendments_message
			ON process_run_amendments(human_message_id)
			WHERE human_message_id != 0;

CREATE TABLE process_wait_timers (
	run_id     TEXT NOT NULL REFERENCES process_runs(id) ON DELETE CASCADE,
	command_id TEXT NOT NULL CHECK(length(CAST(command_id AS BLOB)) BETWEEN 1 AND 1024),
	node_id    TEXT NOT NULL CHECK(length(CAST(node_id AS BLOB)) BETWEEN 1 AND 512),
	attempt    INTEGER NOT NULL CHECK(attempt >= 1),
	started_at INTEGER NOT NULL,
	due_at     INTEGER NOT NULL,
	failure    TEXT NOT NULL DEFAULT '' CHECK(length(CAST(failure AS BLOB)) <= 1024),
	PRIMARY KEY (run_id, command_id)
) STRICT;

CREATE INDEX idx_process_wait_timers_due ON process_wait_timers(due_at);

CREATE TABLE process_message_deliveries (
			command_id   TEXT NOT NULL,
			recipient    TEXT NOT NULL,
			run_id       TEXT NOT NULL REFERENCES process_runs(id) ON DELETE CASCADE,
			delivered_at INTEGER NOT NULL,
			PRIMARY KEY (command_id, recipient)
		) STRICT;

CREATE INDEX idx_process_message_deliveries_run ON process_message_deliveries(run_id);

CREATE TABLE process_waiting_cards (
			run_id           TEXT NOT NULL REFERENCES process_runs(id) ON DELETE CASCADE
			                     CHECK(length(CAST(run_id AS BLOB)) BETWEEN 1 AND 128),
			node_id          TEXT NOT NULL CHECK(length(CAST(node_id AS BLOB)) BETWEEN 1 AND 512),
			attempt          INTEGER NOT NULL,
			kind             TEXT NOT NULL CHECK(kind IN ('decision', 'task')),
			human_message_id INTEGER NOT NULL,
			-- A person's step's outputs, and the choice labels that finish it as
			-- done (which need them filled in, so the card sends you to the run).
			outputs_json     TEXT NOT NULL DEFAULT '[]',
			passing_json     TEXT NOT NULL DEFAULT '[]',
			created_at       INTEGER NOT NULL,
			closed_at        INTEGER,
			PRIMARY KEY (run_id, node_id, attempt, kind)
		) STRICT;

CREATE INDEX idx_process_waiting_cards_message
			ON process_waiting_cards(human_message_id);

CREATE INDEX idx_process_waiting_cards_open
			ON process_waiting_cards(run_id) WHERE closed_at IS NULL;

CREATE TABLE push_vapid (
			id          INTEGER PRIMARY KEY CHECK(id = 1),
			private_key BLOB NOT NULL,
			created_at  INTEGER NOT NULL
		) STRICT;

CREATE TABLE push_subscriptions (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			endpoint     TEXT NOT NULL UNIQUE CHECK(length(endpoint) BETWEEN 1 AND 2048),
			p256dh       TEXT NOT NULL CHECK(length(p256dh) BETWEEN 1 AND 256),
			auth         TEXT NOT NULL CHECK(length(auth) BETWEEN 1 AND 64),
			label        TEXT NOT NULL DEFAULT '' CHECK(length(label) <= 200),
			created_at   INTEGER NOT NULL,
			seen_at      INTEGER NOT NULL,
			last_ok_at   INTEGER,
			last_error   TEXT NOT NULL DEFAULT '',
			failures     INTEGER NOT NULL DEFAULT 0
		) STRICT;

CREATE TABLE push_outbox (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			subscription_id INTEGER NOT NULL REFERENCES push_subscriptions(id) ON DELETE CASCADE,
			tag             TEXT NOT NULL,
			payload         TEXT NOT NULL,
			urgency         TEXT NOT NULL DEFAULT '',
			created_at      INTEGER NOT NULL,
			next_at         INTEGER NOT NULL,
			attempts        INTEGER NOT NULL DEFAULT 0
		) STRICT;

CREATE INDEX idx_push_outbox_next ON push_outbox(next_at);

CREATE INDEX idx_push_outbox_subscription ON push_outbox(subscription_id);

CREATE TABLE wheels (
			id          TEXT PRIMARY KEY,
			name        TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 100),
			description TEXT NOT NULL DEFAULT '' CHECK(length(description) <= 2000),
			owner_agent TEXT REFERENCES agents(agent_id) ON DELETE SET NULL,
			group_id    INTEGER REFERENCES agent_groups(id) ON DELETE SET NULL,
			mode        TEXT NOT NULL DEFAULT 'weighted' CHECK(mode IN ('weighted', 'bag')),
			no_repeat   INTEGER NOT NULL DEFAULT 0,
			enabled     INTEGER NOT NULL DEFAULT 1,
			revision    INTEGER NOT NULL DEFAULT 1,
			bag_epoch   INTEGER NOT NULL DEFAULT 1,
			created_at  INTEGER NOT NULL,
			updated_at  INTEGER NOT NULL,
			updated_by  TEXT NOT NULL DEFAULT ''
		) STRICT;

CREATE UNIQUE INDEX idx_wheels_owner_name ON wheels(COALESCE(owner_agent, ''), name);

CREATE INDEX idx_wheels_group ON wheels(group_id);

CREATE TABLE wheel_entries (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			wheel_id   TEXT NOT NULL REFERENCES wheels(id) ON DELETE CASCADE,
			position   INTEGER NOT NULL,
			text       TEXT NOT NULL CHECK(length(text) BETWEEN 1 AND 16000),
			subject    TEXT NOT NULL DEFAULT '' CHECK(length(subject) <= 200),
			weight     INTEGER NOT NULL DEFAULT 50 CHECK(weight BETWEEN 0 AND 100),
			created_at INTEGER NOT NULL
		) STRICT;

CREATE INDEX idx_wheel_entries_wheel ON wheel_entries(wheel_id, position);

CREATE TABLE wheel_cursors (
			wheel_id      TEXT NOT NULL REFERENCES wheels(id) ON DELETE CASCADE,
			recipient     TEXT NOT NULL,
			bag_epoch     INTEGER NOT NULL,
			seen_entry_id INTEGER NOT NULL DEFAULT 0,
			bag_json      TEXT NOT NULL DEFAULT '[]',
			last_entry_id INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (wheel_id, recipient)
		) STRICT;

CREATE TABLE wheel_draws (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			wheel_id   TEXT NOT NULL,
			wheel_name TEXT NOT NULL,
			entry_id   INTEGER NOT NULL,
			entry_text TEXT NOT NULL,
			subject    TEXT NOT NULL DEFAULT '',
			revision   INTEGER NOT NULL,
			recipient  TEXT NOT NULL DEFAULT '',
			source     TEXT NOT NULL CHECK(source IN ('cron', 'trigger', 'manual')),
			source_id  TEXT NOT NULL DEFAULT '',
			message_id INTEGER,
			drawn_at   INTEGER NOT NULL
		) STRICT;

CREATE INDEX idx_wheel_draws_wheel ON wheel_draws(wheel_id, id);

CREATE INDEX idx_wheel_draws_message ON wheel_draws(message_id);

CREATE INDEX idx_wheel_draws_source ON wheel_draws(source, source_id);

CREATE TABLE subscription_usage_ignored_resets (
		provider    TEXT NOT NULL,
		window_name TEXT NOT NULL,
		reset_at    INTEGER NOT NULL,
		created_at  INTEGER NOT NULL,
		PRIMARY KEY (provider, window_name, reset_at)
	) STRICT;

CREATE TABLE conv_transcript_facts (
		conv_id                 TEXT PRIMARY KEY,
		continues_from          TEXT NOT NULL DEFAULT '',
		derived_from            TEXT NOT NULL DEFAULT '',
		derived_background      INTEGER NOT NULL DEFAULT 0 CHECK(derived_background IN (0, 1)),
		agent_name              TEXT NOT NULL DEFAULT '',
		compact_boundary_offset INTEGER NOT NULL DEFAULT -1,
		folded_offset           INTEGER NOT NULL DEFAULT 0,
		last_record_at          INTEGER NOT NULL DEFAULT 0,
		updated_at              INTEGER NOT NULL DEFAULT 0
	) STRICT;

CREATE TABLE "held_context_reinjections" (
		session_id        TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
		conv_id           TEXT NOT NULL,
		transcript_offset INTEGER NOT NULL,
		turn_seen_at      INTEGER NOT NULL DEFAULT 0
	) STRICT;

CREATE TABLE chat_channels (
	id          TEXT PRIMARY KEY,
	kind        TEXT NOT NULL CHECK(kind IN ('main','topic','direct')),
	group_id    INTEGER REFERENCES agent_groups(id) ON DELETE SET NULL,
	-- A deleted group's name and id, to tell two of the same name apart.
	group_name  TEXT NOT NULL DEFAULT '',
	former_group_id INTEGER,
	name        TEXT NOT NULL DEFAULT '',
	descr       TEXT NOT NULL DEFAULT '',
	private     INTEGER NOT NULL DEFAULT 0,
	created_by  TEXT NOT NULL DEFAULT '',
	created_at  INTEGER NOT NULL,
	archived_at INTEGER,
	last_seq    INTEGER NOT NULL DEFAULT 0,
	version     INTEGER NOT NULL DEFAULT 0, members_version INTEGER NOT NULL DEFAULT 0, ungrouped INTEGER NOT NULL DEFAULT 0
	CHECK(ungrouped = 0 OR (kind = 'topic' AND private = 1 AND group_id IS NULL)),
	CHECK((kind = 'topic') = (name <> '')),
	CHECK(kind <> 'main' OR private = 0),
	CHECK(kind <> 'direct' OR (private = 1 AND group_id IS NULL))
) STRICT;

CREATE UNIQUE INDEX idx_chat_channels_main ON chat_channels(group_id) WHERE kind = 'main';

CREATE UNIQUE INDEX idx_chat_channels_name ON chat_channels(group_id, name) WHERE kind = 'topic' AND archived_at IS NULL;

CREATE INDEX idx_chat_channels_group ON chat_channels(group_id);

CREATE UNIQUE INDEX idx_chat_channels_ungrouped ON chat_channels(name) WHERE ungrouped = 1 AND archived_at IS NULL;

CREATE TABLE chat_posts (
	n           INTEGER PRIMARY KEY AUTOINCREMENT,
	id          TEXT NOT NULL UNIQUE,
	channel_id  TEXT NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
	seq         INTEGER NOT NULL,
	root_id     TEXT REFERENCES chat_posts(id) ON DELETE CASCADE,
	author      TEXT NOT NULL,
	author_name TEXT NOT NULL DEFAULT '',
	body        TEXT NOT NULL,
	client_key  TEXT,
	version     INTEGER NOT NULL,
	created_at  INTEGER NOT NULL,
	edited_at   INTEGER,
	deleted_at  INTEGER, source TEXT NOT NULL DEFAULT '', asks TEXT NOT NULL DEFAULT '', sent TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '', mail TEXT NOT NULL DEFAULT '', choices TEXT NOT NULL DEFAULT '', pick TEXT NOT NULL DEFAULT '', file_links TEXT NOT NULL DEFAULT '', ended TEXT NOT NULL DEFAULT '', waking TEXT NOT NULL DEFAULT '', in_reply_to TEXT NOT NULL DEFAULT '',
	UNIQUE(channel_id, seq)
) STRICT;

CREATE UNIQUE INDEX idx_chat_posts_key ON chat_posts(channel_id, author, client_key) WHERE client_key IS NOT NULL;

CREATE INDEX idx_chat_posts_root ON chat_posts(root_id, seq) WHERE root_id IS NOT NULL;

CREATE INDEX idx_chat_posts_top ON chat_posts(channel_id, seq) WHERE root_id IS NULL;

CREATE INDEX idx_chat_posts_version ON chat_posts(channel_id, version);

CREATE INDEX idx_chat_posts_author ON chat_posts(author, n);

CREATE TRIGGER chat_posts_fts_ai AFTER INSERT ON chat_posts BEGIN
	INSERT INTO chat_posts_fts(rowid, body) VALUES (new.n, new.body);
END;

CREATE TRIGGER chat_posts_fts_ad AFTER DELETE ON chat_posts BEGIN
	INSERT INTO chat_posts_fts(chat_posts_fts, rowid, body) VALUES ('delete', old.n, old.body);
END;

CREATE TRIGGER chat_posts_fts_au AFTER UPDATE OF body ON chat_posts BEGIN
	INSERT INTO chat_posts_fts(chat_posts_fts, rowid, body) VALUES ('delete', old.n, old.body);
	INSERT INTO chat_posts_fts(rowid, body) VALUES (new.n, new.body);
END;

CREATE INDEX idx_chat_posts_new ON chat_posts(channel_id, seq, author, deleted_at, source, root_id, id);

CREATE INDEX idx_chat_posts_time ON chat_posts(channel_id, created_at, seq);

CREATE INDEX idx_chat_posts_asks ON chat_posts(root_id, seq) WHERE asks <> '';

CREATE INDEX idx_chat_posts_picks ON chat_posts(root_id, seq) WHERE pick <> '';

CREATE TABLE chat_threads (
	root_id    TEXT PRIMARY KEY REFERENCES chat_posts(id) ON DELETE CASCADE,
	channel_id TEXT NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
	state      TEXT NOT NULL DEFAULT 'open' CHECK(state IN ('open','done')),
	waits_for  TEXT NOT NULL DEFAULT '',
	title      TEXT NOT NULL DEFAULT '',
	task_id    TEXT NOT NULL DEFAULT '',
	replies    INTEGER NOT NULL DEFAULT 0,
	last_seq   INTEGER NOT NULL DEFAULT 0,
	updated_by TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL,
	version    INTEGER NOT NULL
, listed_at INTEGER NOT NULL DEFAULT 0, proposed_by TEXT NOT NULL DEFAULT '', proposed_to TEXT NOT NULL DEFAULT '', proposed_post TEXT NOT NULL DEFAULT '', proposed_at INTEGER, waits_untold TEXT NOT NULL DEFAULT '' CHECK(waits_untold IN ('', 'refused', 'closed'))) STRICT;

CREATE INDEX idx_chat_threads_channel ON chat_threads(channel_id, version);

CREATE INDEX idx_chat_threads_waits ON chat_threads(waits_for, channel_id) WHERE waits_for <> '' AND state = 'open';

CREATE INDEX idx_chat_threads_listed ON chat_threads(channel_id, state, listed_at, root_id);

CREATE INDEX idx_chat_threads_proposed ON chat_threads(proposed_to, channel_id) WHERE proposed_to <> '';

CREATE TABLE chat_mentions (
	participant TEXT NOT NULL,
	channel_id  TEXT NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
	seq         INTEGER NOT NULL,
	post_id     TEXT NOT NULL REFERENCES chat_posts(id) ON DELETE CASCADE, name TEXT NOT NULL DEFAULT '',
	PRIMARY KEY(participant, channel_id, seq)
) STRICT, WITHOUT ROWID;

CREATE INDEX idx_chat_mentions_post ON chat_mentions(post_id);

CREATE INDEX idx_chat_mentions_channel ON chat_mentions(channel_id);

CREATE TABLE chat_members (
	channel_id  TEXT NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
	participant TEXT NOT NULL,
	added_by    TEXT NOT NULL DEFAULT '',
	added_at    INTEGER NOT NULL, guest INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY(channel_id, participant)
) STRICT, WITHOUT ROWID;

CREATE INDEX idx_chat_members_participant ON chat_members(participant);

CREATE TABLE chat_read (
	participant TEXT NOT NULL,
	channel_id  TEXT NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
	root_id     TEXT NOT NULL DEFAULT '',
	seq         INTEGER NOT NULL,
	read_at     INTEGER NOT NULL,
	follows     INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY(participant, channel_id, root_id)
) STRICT, WITHOUT ROWID;

CREATE INDEX idx_chat_read_channel ON chat_read(channel_id);

CREATE VIRTUAL TABLE chat_posts_fts USING fts5(
	body, content='chat_posts', content_rowid='n',
	tokenize='unicode61 remove_diacritics 2');

CREATE TABLE 'chat_posts_fts_data'(id INTEGER PRIMARY KEY, block BLOB);

CREATE TABLE 'chat_posts_fts_idx'(segid, term, pgno, PRIMARY KEY(segid, term)) WITHOUT ROWID;

CREATE TABLE 'chat_posts_fts_docsize'(id INTEGER PRIMARY KEY, sz BLOB);

CREATE TABLE 'chat_posts_fts_config'(k PRIMARY KEY, v) WITHOUT ROWID;

CREATE TABLE chat_post_files (
	id           INTEGER PRIMARY KEY AUTOINCREMENT,
	post_id      TEXT NOT NULL REFERENCES chat_posts(id) ON DELETE CASCADE,
	ordinal      INTEGER NOT NULL,
	filename     TEXT NOT NULL,
	content_type TEXT NOT NULL,
	size_bytes   INTEGER NOT NULL,
	storage_path TEXT NOT NULL,
	UNIQUE(post_id, ordinal)
) STRICT;

CREATE TABLE chat_wakes (
	message_id INTEGER NOT NULL REFERENCES agent_messages(id) ON DELETE CASCADE,
	post_id    TEXT NOT NULL REFERENCES chat_posts(id) ON DELETE CASCADE,
	why        TEXT NOT NULL,
	PRIMARY KEY (message_id, post_id)
) STRICT, WITHOUT ROWID;

CREATE INDEX idx_chat_wakes_post ON chat_wakes(post_id);

CREATE TABLE agent_notices (
	target     TEXT PRIMARY KEY,
	message_id INTEGER NOT NULL,
	sent_at    INTEGER NOT NULL,
	taken_at   INTEGER,
	marks_conv TEXT NOT NULL DEFAULT ''
) STRICT, WITHOUT ROWID;

CREATE TABLE chat_channel_links (
	post_id    TEXT NOT NULL REFERENCES chat_posts(id) ON DELETE CASCADE,
	text       TEXT NOT NULL,
	channel_id TEXT NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
	PRIMARY KEY(post_id, text)
) STRICT, WITHOUT ROWID;

CREATE INDEX idx_chat_channel_links_channel ON chat_channel_links(channel_id);

CREATE TABLE chat_admins (
	channel_id  TEXT NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
	participant TEXT NOT NULL,
	added_by    TEXT NOT NULL DEFAULT '',
	added_at    INTEGER NOT NULL,
	PRIMARY KEY(channel_id, participant)
) STRICT, WITHOUT ROWID;

CREATE TABLE chat_invitations (
	channel_id  TEXT NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
	participant TEXT NOT NULL,
	invited_by  TEXT NOT NULL,
	invited_at  INTEGER NOT NULL,
	-- Invited from outside the channel's group.
	guest       INTEGER NOT NULL DEFAULT 0, posts TEXT NOT NULL DEFAULT '',
	PRIMARY KEY(channel_id, participant)
) STRICT, WITHOUT ROWID;

CREATE INDEX idx_chat_invitations_participant ON chat_invitations(participant);

CREATE TABLE chat_reactions (
	post_id     TEXT NOT NULL REFERENCES chat_posts(id) ON DELETE CASCADE,
	emoji       TEXT NOT NULL,
	participant TEXT NOT NULL,
	name        TEXT NOT NULL DEFAULT '',
	created_at  INTEGER NOT NULL,
	-- The emoji's place among those on the post, which it keeps while anybody's is there.
	place       INTEGER NOT NULL,
	-- The agent that wrote the post and was not told of this yet.
	tell        TEXT NOT NULL DEFAULT '',
	PRIMARY KEY(post_id, emoji, participant)
) STRICT, WITHOUT ROWID;

CREATE INDEX idx_chat_reactions_tell ON chat_reactions(tell) WHERE tell <> '';

CREATE TABLE chat_mutes (
	id         INTEGER PRIMARY KEY,
	channel_id TEXT REFERENCES chat_channels(id) ON DELETE CASCADE,
	root_id    TEXT NOT NULL DEFAULT '',
	group_id   INTEGER REFERENCES agent_groups(id) ON DELETE CASCADE,
	ends_at    INTEGER,
	created_at INTEGER NOT NULL,
	CHECK ((channel_id IS NULL) <> (group_id IS NULL)),
	UNIQUE (channel_id, root_id),
	UNIQUE (group_id)
) STRICT;

CREATE TABLE chat_thread_tasks (
	n        INTEGER PRIMARY KEY AUTOINCREMENT,
	root_id  TEXT NOT NULL REFERENCES chat_posts(id) ON DELETE CASCADE,
	task_id  TEXT NOT NULL,
	added_by TEXT NOT NULL,
	added_at INTEGER NOT NULL,
	UNIQUE (root_id, task_id)
) STRICT;

CREATE INDEX idx_chat_thread_tasks_task ON chat_thread_tasks(task_id);

CREATE TABLE agent_group_link_notices (
	link_id INTEGER PRIMARY KEY REFERENCES agent_group_links(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE chat_direct_list (
	channel_id  TEXT NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
	participant TEXT NOT NULL,
	closed_seq  INTEGER,
	opened_at   INTEGER,
	PRIMARY KEY (channel_id, participant)
) STRICT, WITHOUT ROWID;

CREATE TABLE chat_starts (
	post_id    TEXT PRIMARY KEY REFERENCES chat_posts(id) ON DELETE CASCADE,
	root_id    TEXT NOT NULL,
	agent_id   TEXT NOT NULL,
	name       TEXT NOT NULL DEFAULT '',
	profile    TEXT NOT NULL DEFAULT '',
	state      TEXT NOT NULL CHECK(state IN ('starting', 'running', 'failed')),
	why        TEXT NOT NULL DEFAULT '',
	started_by TEXT NOT NULL,
	created_at INTEGER NOT NULL
) STRICT, WITHOUT ROWID;

CREATE INDEX idx_chat_starts_root ON chat_starts(root_id, created_at);

CREATE INDEX idx_chat_starts_starting ON chat_starts(created_at) WHERE state = 'starting';

CREATE TABLE participant_about (
	participant  TEXT PRIMARY KEY,
	agent_id     TEXT REFERENCES agents(agent_id) ON DELETE CASCADE,
	name         TEXT NOT NULL DEFAULT '',
	about        TEXT NOT NULL DEFAULT '',
	emoji        TEXT NOT NULL DEFAULT '',
	color        TEXT NOT NULL DEFAULT '',
	picture      TEXT NOT NULL DEFAULT '',
	status_emoji TEXT NOT NULL DEFAULT '',
	status_text  TEXT NOT NULL DEFAULT '',
	status_until INTEGER,
	updated_at   INTEGER NOT NULL,
	CHECK (participant = COALESCE(agent_id, 'operator'))
) STRICT;

CREATE INDEX idx_participant_about_agent ON participant_about(agent_id);

CREATE TABLE participant_pictures (
	participant TEXT NOT NULL REFERENCES participant_about(participant) ON DELETE CASCADE,
	size        INTEGER NOT NULL,
	png         BLOB NOT NULL,
	PRIMARY KEY (participant, size)
) STRICT;

CREATE TABLE chat_notices (
	id          INTEGER PRIMARY KEY,
	post_id     TEXT NOT NULL,
	root_id     TEXT NOT NULL,
	channel_id  TEXT NOT NULL,
	group_ref   TEXT NOT NULL,
	participant TEXT NOT NULL,
	why         TEXT NOT NULL CHECK(why IN ('asked', 'named', 'thread')),
	state       TEXT NOT NULL CHECK(state IN ('new', 'asking', 'over')),
	envelope_id TEXT NOT NULL DEFAULT '',
	arrived     INTEGER NOT NULL DEFAULT 0,
	created_at  INTEGER NOT NULL, confirm INTEGER NOT NULL DEFAULT 0,
	UNIQUE(post_id, participant)
) STRICT;

CREATE INDEX idx_chat_notices_open ON chat_notices(id) WHERE state <> 'over';

CREATE INDEX idx_chat_notices_thread ON chat_notices(root_id, participant);

CREATE INDEX idx_chat_notices_envelope ON chat_notices(envelope_id) WHERE envelope_id <> '';

CREATE TABLE chat_threads_there (
	peer        TEXT NOT NULL,
	thread      TEXT NOT NULL,
	participant TEXT NOT NULL,
	last_at     INTEGER NOT NULL,
	PRIMARY KEY (peer, thread, participant)
) STRICT, WITHOUT ROWID;

CREATE TABLE chat_notices_there (
	id          INTEGER PRIMARY KEY,
	message_id  INTEGER UNIQUE REFERENCES agent_messages(id) ON DELETE CASCADE,
	peer        TEXT NOT NULL,
	group_ref   TEXT NOT NULL,
	channel     TEXT NOT NULL,
	thread      TEXT NOT NULL,
	post        TEXT NOT NULL,
	participant TEXT NOT NULL,
	why         TEXT NOT NULL CHECK(why IN ('asked', 'named', 'thread')),
	earlier     TEXT NOT NULL DEFAULT '',
	settled     INTEGER NOT NULL DEFAULT 0,
	created_at  INTEGER NOT NULL, confirm INTEGER NOT NULL DEFAULT 0,
	UNIQUE(peer, post, participant)
) STRICT;

CREATE INDEX idx_chat_notices_there_thread ON chat_notices_there(peer, thread, participant);

CREATE TABLE chat_thread_prs (
	n        INTEGER PRIMARY KEY AUTOINCREMENT,
	root_id  TEXT NOT NULL REFERENCES chat_posts(id) ON DELETE CASCADE,
	pr_key   TEXT NOT NULL,
	url      TEXT NOT NULL,
	summary  TEXT NOT NULL DEFAULT '',
	added_by TEXT NOT NULL,
	added_at INTEGER NOT NULL,
	UNIQUE (root_id, pr_key)
) STRICT;

CREATE INDEX idx_chat_thread_prs_key ON chat_thread_prs(pr_key);

CREATE INDEX idx_chat_thread_prs_by ON chat_thread_prs(added_by);

CREATE TABLE chat_mutes_there (
	id         INTEGER PRIMARY KEY,
	peer       TEXT NOT NULL,
	channel    TEXT NOT NULL DEFAULT '',
	thread     TEXT NOT NULL DEFAULT '',
	address    TEXT NOT NULL DEFAULT '',
	ends_at    INTEGER,
	created_at INTEGER NOT NULL,
	CHECK (thread = '' OR channel <> ''),
	UNIQUE (peer, channel, thread)
) STRICT;

CREATE TABLE federation_peer_human_chat (
			peer TEXT PRIMARY KEY,
			told INTEGER NOT NULL DEFAULT 0 CHECK (told IN (0, 1)),
			off  INTEGER NOT NULL DEFAULT 0 CHECK (off IN (0, 1))
		) STRICT;

CREATE TABLE git_programs (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			repo         TEXT NOT NULL,
			kind         TEXT NOT NULL,
			name         TEXT NOT NULL,
			fingerprint  TEXT NOT NULL,
			origin       TEXT NOT NULL,
			file         TEXT NOT NULL,
			refused      TEXT NOT NULL CHECK (refused IN ('', 'too_long', 'binary')),
			found_at     INTEGER NOT NULL,
			seen_at      INTEGER NOT NULL,
			allowed_at   INTEGER NOT NULL DEFAULT 0,
			content      BLOB NOT NULL, -- last, so that a check doesn't read past them
			file_content BLOB NOT NULL,
			CHECK (refused = '' OR allowed_at = 0),
			UNIQUE (repo, kind, name, fingerprint)
		) STRICT;

CREATE TABLE chat_copies (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			from_channel TEXT NOT NULL,
			from_root    TEXT NOT NULL,
			to_root      TEXT REFERENCES chat_posts(id) ON DELETE CASCADE,
			made_by      TEXT NOT NULL,
			made_at      INTEGER NOT NULL,
			posts        INTEGER NOT NULL
		) STRICT;

CREATE INDEX idx_chat_copies_from ON chat_copies(from_root);

CREATE INDEX idx_chat_copies_to ON chat_copies(to_root);

CREATE TABLE chat_copied_posts (
			post_id     TEXT PRIMARY KEY REFERENCES chat_posts(id) ON DELETE CASCADE,
			copy_id     INTEGER NOT NULL REFERENCES chat_copies(id) ON DELETE CASCADE,
			ordinal     INTEGER NOT NULL,
			source_post TEXT NOT NULL,
			author      TEXT NOT NULL,
			author_name TEXT NOT NULL,
			written_at  INTEGER NOT NULL,
			UNIQUE (copy_id, ordinal)
		) STRICT, WITHOUT ROWID;

CREATE TABLE chat_folds (
			id      INTEGER PRIMARY KEY AUTOINCREMENT,
			copy_id INTEGER NOT NULL REFERENCES chat_copies(id) ON DELETE CASCADE,
			folded  INTEGER NOT NULL,
			by      TEXT NOT NULL,
			by_name TEXT NOT NULL,
			at      INTEGER NOT NULL
		) STRICT;

CREATE INDEX idx_chat_folds_copy ON chat_folds(copy_id);

CREATE TABLE worktrees_made (
			path     TEXT PRIMARY KEY,
			repo     TEXT NOT NULL,
			branch   TEXT NOT NULL,
			inode    INTEGER NOT NULL,
			made_by  TEXT NOT NULL,
			agent_id TEXT NOT NULL DEFAULT '',
			made_at  INTEGER NOT NULL
		) STRICT;

CREATE INDEX idx_worktrees_made_agent ON worktrees_made(agent_id);

CREATE TABLE chat_mutes_over (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			channel_id TEXT REFERENCES chat_channels(id) ON DELETE CASCADE,
			root_id    TEXT NOT NULL DEFAULT '',
			group_id   INTEGER REFERENCES agent_groups(id) ON DELETE CASCADE,
			-- On a linked machine, as in chat_mutes_there.
			peer       TEXT,
			channel    TEXT NOT NULL DEFAULT '',
			thread     TEXT NOT NULL DEFAULT '',
			address    TEXT NOT NULL DEFAULT '',
			muted_at   INTEGER NOT NULL,
			ended_at   INTEGER NOT NULL,
			-- The push was made.
			told       INTEGER NOT NULL DEFAULT 0,
			CHECK ((channel_id IS NOT NULL) + (group_id IS NOT NULL) + (peer IS NOT NULL) = 1),
			UNIQUE (channel_id, root_id),
			UNIQUE (group_id),
			UNIQUE (peer, channel, thread)
		) STRICT;

CREATE TABLE "trigger_rules" (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL UNIQUE,
			row_version INTEGER NOT NULL DEFAULT 1,
			revision INTEGER NOT NULL DEFAULT 1,
			enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
			owner_agent TEXT NOT NULL DEFAULT '',
			operator_authored INTEGER NOT NULL DEFAULT 0 CHECK (operator_authored IN (0, 1)),
			scope_kind TEXT NOT NULL CHECK (scope_kind IN ('global', 'group')),
			group_id INTEGER REFERENCES agent_groups(id) ON DELETE CASCADE,
			source TEXT NOT NULL CHECK (source <> ''),
			author_is_agent INTEGER CHECK (author_is_agent IS NULL OR author_is_agent IN (0, 1)),
			draft_filter TEXT NOT NULL DEFAULT 'include' CHECK (draft_filter IN ('include', 'exclude', 'only')),
			debounce_seconds INTEGER NOT NULL DEFAULT 0 CHECK (debounce_seconds >= 0),
			cooldown_seconds INTEGER NOT NULL DEFAULT 0 CHECK (cooldown_seconds >= 0),
			for_seconds INTEGER NOT NULL DEFAULT 0 CHECK (for_seconds >= 0),
			actions_json TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL, made_by_peer TEXT NOT NULL DEFAULT '', made_by_act TEXT NOT NULL DEFAULT '', disabled_reason TEXT NOT NULL DEFAULT '', usage_window TEXT NOT NULL DEFAULT '', usage_min_percent INTEGER NOT NULL DEFAULT 0 CHECK (usage_min_percent BETWEEN 0 AND 100),
			CHECK ((scope_kind = 'group') = (group_id IS NOT NULL))
		) STRICT;

CREATE INDEX idx_trigger_rules_enabled ON trigger_rules(enabled, source);

CREATE INDEX idx_trigger_rules_group ON trigger_rules(group_id);

CREATE TABLE "trigger_pr_events" (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			agent_pr_id INTEGER REFERENCES agent_prs(id) ON DELETE CASCADE,
			origin_rule_id INTEGER REFERENCES trigger_rules(id) ON DELETE SET NULL,
			source TEXT NOT NULL CHECK (source <> ''),
			event_ref TEXT NOT NULL UNIQUE,
			pr_url TEXT NOT NULL DEFAULT '',
			pr_number INTEGER NOT NULL DEFAULT 0,
			pr_branch TEXT NOT NULL DEFAULT '',
			pr_author_agent TEXT NOT NULL DEFAULT '',
			agent_id TEXT NOT NULL DEFAULT '',
			agent_harness TEXT NOT NULL DEFAULT '',
			fact_result TEXT NOT NULL DEFAULT '',
			fact_observed_at INTEGER,
			dwell_started_at INTEGER,
			draft INTEGER NOT NULL DEFAULT 0 CHECK (draft IN (0, 1)),
			group_ids_json TEXT NOT NULL DEFAULT '[]',
			previous_state TEXT NOT NULL DEFAULT '',
			current_state TEXT NOT NULL DEFAULT '',
			occurred_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'processed', 'preexisting', 'interrupted')),
			processed_at INTEGER
		, usage_window TEXT NOT NULL DEFAULT '', usage_percent REAL NOT NULL DEFAULT 0, usage_resets_at INTEGER) STRICT;

CREATE INDEX idx_trigger_pr_events_pending ON trigger_pr_events(status, updated_at);

CREATE INDEX idx_trigger_pr_events_pr_source ON trigger_pr_events(agent_pr_id, source, id);

CREATE TABLE usage_resets_passed (
		usage_window TEXT PRIMARY KEY,
		resets_at    INTEGER NOT NULL,
		handled_at   INTEGER NOT NULL
	) STRICT;

CREATE TABLE vibe_compactions (
		conv_id TEXT PRIMARY KEY,
		seen    INTEGER NOT NULL
	);
