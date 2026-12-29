package fleetbackup

// columnRule says what a restore does with a column that can hold a path of
// the old machine.
type columnRule int

const (
	// rewritePath: the value is a path.
	rewritePath columnRule = iota + 1
	// rewriteJSON: a JSON document with paths in it; a value that is not JSON
	// is treated as a path.
	rewriteJSON
	// rewriteText: text that a program reads, with paths in it.
	rewriteText
	// keep: what was said or done, or what belongs to another machine. The
	// path stays as it was then.
	keep
)

// pathColumns classifies every column of the main database that can hold a
// path. A new text column belongs here, or in testdata/columns_without_paths.txt
// if it cannot hold one; a test fails until it is in one of them.
var pathColumns = map[string]columnRule{
	"agent_federation_presence.arrival_rollback_json": rewriteJSON,
	"agent_groups.default_cwd":                        rewritePath,
	"agent_groups.environment_json":                   rewriteJSON,
	"agent_host_routes.target":                        rewritePath,
	"agent_message_attachments.storage_path":          rewritePath,
	"chat_post_files.storage_path":                    rewritePath,
	"agent_prs.validated_repo_root":                   rewritePath,
	"agent_routes.target":                             rewritePath,
	"agent_startup_snapshots.worktree_path":           rewritePath,
	"agent_workdir.dir":                               rewritePath,
	"agent_workdir.worktree_root":                     rewritePath,
	"agent_workspace.cwd":                             rewritePath,
	"agents.effective_sandbox_config":                 rewriteJSON,
	"agents.initial_spawn_config":                     rewriteJSON,
	"agents.launch_layers":                            rewriteJSON,
	"agents.relaunch_profile":                         rewriteJSON,
	"ask_threads.cwd":                                 rewritePath,
	"codex_native_permission_profiles.profile_toml":   rewriteText,
	"codex_telemetry_checkpoints.data":                rewriteJSON,
	"conv_branch_history.repo_dir":                    rewritePath,
	"conv_index.full_path":                            rewritePath,
	"conv_index.project_dir":                          rewritePath,
	"conv_index.project_path":                         rewritePath,
	"conversation_resume_profiles.profile_json":       rewriteJSON,
	"dashboard_prefs.value":                           rewriteJSON,
	"export_jobs.artifact_path":                       rewritePath,
	"federation_node_profile_assignments.snapshot":    rewriteJSON,
	"federation_node_profiles.definition":             rewriteJSON,
	"federation_repos.definition":                     rewriteJSON,
	"federation_worker_defaults.snapshot":             rewriteJSON,
	"group_pages.target":                              rewritePath,
	"group_pages.worktree":                            rewritePath,
	"group_template_agents.profile_inline":            rewriteJSON,
	"human_message_attachments.storage_path":          rewritePath,
	"human_messages.file_links":                       rewriteJSON,
	"managed_instruction_launches.resources":          rewriteJSON,
	"managed_instruction_launches.root":               rewritePath,
	"opencode_agent_state_allocations.state_root":     rewritePath,
	"pending_spawns.codex_state_root":                 rewritePath,
	"pending_spawns.effective_sandbox_config":         rewriteJSON,
	"pending_spawns.worktree_path":                    rewritePath,
	"queued_spawns.draft":                             rewriteJSON,
	"sandbox_profiles.agent_directories_json":         rewriteJSON,
	"sandbox_profiles.environment_json":               rewriteJSON,
	"sandbox_profiles.filesystem_json":                rewriteJSON,
	"sandbox_profiles.filesystem_root":                rewritePath,
	"sandbox_profiles.filesystem_spellings_json":      rewriteJSON,
	"sandbox_profiles.pre_launch_json":                rewriteJSON,
	"sandbox_profiles.tmpfs_json":                     rewriteJSON,
	"sandbox_profiles.unix_sockets_json":              rewriteJSON,
	"sessions.cwd":                                    rewritePath,
	"sessions.effective_sandbox_config":               rewriteJSON,
	"sessions.last_statusline_json":                   rewriteJSON,
	// Only its path is read again; the device and inode numbers next to it
	// are a record of the old launch.
	"sessions.resume_provenance":      rewriteJSON,
	"spawn_profiles.environment_json": rewriteJSON,
	"spawn_queue.proof_dirs":          rewriteJSON,
	"spawn_queue.request_body":        rewriteJSON,
	"trigger_rules.actions_json":      rewriteJSON,

	"access_requests.body_preview":               keep,
	"agent_cron_jobs.body":                       keep,
	"agent_cron_jobs.spawn_instruction_template": keep,
	"agent_federation_presence.arrival_offer":    keep,
	"agent_federation_presence.departure_offer":  keep,
	"agent_federation_presence.transfer_json":    keep,
	"agent_groups.default_context":               keep,
	"agent_messages.body":                        keep,
	"agent_sudo_grants.reason":                   keep,
	"agent_transfer_log.source_home":             keep,
	"agent_transfer_log.target_dir":              keep,
	"agents.retire_reason":                       keep,
	"ask_threads.term_key":                       keep,
	"audit_log.detail":                           keep,
	"chat_channels.descr":                        keep,
	"chat_posts.body":                            keep,
	"chat_posts.choices":                         keep,
	"chat_posts.file_links":                      rewriteJSON,
	"chat_posts.pick":                            keep,
	"conv_index.first_prompt":                    keep,
	"conv_index.summary":                         keep,
	"federation_agent_moves.payload":             keep,
	"federation_jobs.request":                    keep,
	"federation_jobs.result":                     keep,
	"federation_teleport_leases.snapshot":        keep,
	"federation_teleports.snapshot":              keep,
	"group_task_events.body":                     keep,
	"group_task_events.detail":                   keep,
	"group_tasks.body":                           keep,
	"group_tasks.outcome_note":                   keep,
	"human_messages.body":                        keep,
	"pending_spawns.initial_message":             keep,
	"pending_spawns.briefing":                    keep,
	// A run is a record of what was started, and templates are named by their
	// hash. The report names the runs that were under way instead.
	"process_runs.checkpoint_json":             keep,
	"process_runs.params_json":                 keep,
	"process_runs.program_authorizations_json": keep,
	"process_runs.template_snapshot_json":      keep,
	"process_run_events.payload_json":          keep,
	// The name of a terminal on a tmux server that does not exist here.
	"sessions.tmux_session": keep,
	"worktrees_made.path":   rewritePath,
	"worktrees_made.repo":   rewritePath,
}

// machineTables hold only what was true on the old machine: running servers,
// their sockets and ports, sandboxes in force, a cache keyed by folder, and what
// the operator allowed the repositories in their folders there. tclaude fills
// them again as agents start; it asks the operator anew.
var machineTables = []string{
	"codex_app_server_capabilities", "codex_app_server_runtimes", "copilot_api_runtimes", "git_cache",
	"git_programs", "opencode_runtimes", "session_execution_boundaries",
}
