// Sandbox-profile loading and scribe integration. The management DOM is owned
// by management-island.js; the spawn policy preview is plain model/actions code.
import { toast } from './refresh.js';
import { summonHelper } from './get-help.js';
import { createSandboxDraftQueue } from './sandbox-draft-queue.js';
import { managementController } from './management-controller.js';
import { randomUUID } from './insecure-origin.js';

const API = '/api/sandbox-profiles';
const SANDBOX_SCRIBE_NAME = 'sandbox-scribe';
const SANDBOX_SCRIBE_SLUGS = ['sandbox-profiles.draft'];

async function api(path, options = {}) {
  const response = await fetch(path, { credentials: 'same-origin', ...options });
  if (!response.ok) {
    const raw = await response.text();
    try { const body = JSON.parse(raw); throw new Error(body.message || body.error || raw || `HTTP ${response.status}`); }
    catch (error) { if (error instanceof SyntaxError) throw new Error(raw || `HTTP ${response.status}`); throw error; }
  }
  if (response.status === 204) return null;
  return response.json().catch(() => ({}));
}

async function loadSandboxProfiles() {
  const list = await api(API);
  return Array.isArray(list) ? list : [];
}

function sandboxScribeToken() {
  return randomUUID().replaceAll('-', '');
}

function sandboxScribeBrief(token, targetName, seed) {
  return [
    'You are a sandbox-profile scribe. Talk with the human to interactively design one filesystem/environment/network sandbox profile, including optional per-agent generated directories.',
    'Critical safety boundary: create a structured DRAFT only. Never create, edit, delete, assign, or apply a sandbox profile; never launch or relaunch an agent; never request sandbox-profiles.manage. Your purpose-specific permission is sandbox-profiles.draft.',
    'Profile shape: filesystem entries are absolute-path rules with access "read", "write", or "deny". A rule may name a directory or a single regular file (nothing else — no socket, device node, or FIFO). A file rule is how you reopen exactly one path, such as ~/.gitconfig beneath a denied home, without exposing the directory around it; it needs tclaude’s built-in sandbox on Linux, and every other implementation refuses the launch with unsupported_sandbox_profile_file_grant rather than launching without the rule. A "deny" rule must name a directory: there is no way to make a single file absent, so deny the containing directory and reopen the entries that must stay reachable. A read/write entry may also carry an optional absolute "mount_path": the host path in "path" then appears inside the sandbox at "mount_path" instead of at its host path, like a Kubernetes volume mount. Omit mount_path for the ordinary same-path rule — that is what every rule without it means. In the dashboard editor it is the per-rule "⤳" control beside Browse, which renders a filled, coloured glyph on any row that carries one. mount_path is invalid on a "deny" row (a deny hides a host path rather than projecting one), must not be "/", must not land on or inside protected tclaude state or shadow the agentd socket, and two different host paths may not claim the same mount_path (one host path at several mount paths is fine). A host path whose most specific rule is a deny may not be mounted elsewhere. Enforcement needs a real mount namespace, so mount_path works only with tclaude’s built-in sandbox ON LINUX; macOS Seatbelt and every harness-builtin sandbox refuse the launch rather than falling back to the host path — raise that with the human before proposing one. environment values are ordinary non-secret configuration — never credentials. agent_directories is an array of environment-variable names backed by isolated writable directories created at spawn. tmpfs is an array of {path, optional size} rows mounting an EMPTY writable filesystem at a SANDBOX path, backed by no host directory at all and discarded when the agent exits — reach for it when the agent needs scratch space that must not touch or persist on the host (a throwaway build tree, node_modules, a cache you do not want to keep). Its path is a namespace position, not a host path: it is not symlink-resolved, must be absolute (~ expands to the daemon\'s home), must not be "/", may not intersect protected tclaude state or shadow the agentd socket, and may not cover a launch-required directory such as the workspace or the harness state root. A tmpfs shadows whatever was at that path and a narrower filesystem rule beneath it still lands on top, but the SAME sandbox path may not be claimed by both a tmpfs row and a filesystem rule — that is a conflict the daemon refuses rather than folding. size takes the same quantities as a memory limit (512MiB, 4GB); omitted means the kernel default of half of host RAM, which is worth capping because an agent can fill it. Enforcement needs a mount namespace tclaude wholly owns, so it works ONLY with tclaude’s built-in sandbox on Linux — Seatbelt, harness-builtin and resource-only/off refuse the launch with unsupported_sandbox_profile_tmpfs rather than starting without the mount; raise that with the human before proposing one. pre_launch is an ordered array of named bash blocks — {name, script, optional exports[]} — run in the launching shell inside the sandbox, after the profile environment and before the harness starts; authored order is execution order, and a same-named block from a later tier replaces the earlier one in place. Reach for it only when the declarative fields cannot express the setup: a value that must be computed per launch, a directory layout a tool insists on, or a wrapper dropped earlier on PATH. Prefer environment for a fixed value and agent_directories for a private writable directory, because those can be inspected and composed while a script can only be run. Unlike environment, a block may set names that are otherwise reserved — XDG_CONFIG_HOME and PATH — which is much of the point; but never propose exporting XDG_CONFIG_HOME/XDG_CACHE_HOME/XDG_DATA_HOME into the agent itself, because every other XDG-aware tool (gh, git, codex, claude) then loses its configuration: put a wrapper earlier on PATH that scopes them to the one tool. exports names the variables a block promises to define, and the launch fails naming the block if one is missing, so declare them. A failing block aborts the launch by design; tell the human that, and prefer `false` over `exit 1` inside a block so tclaude can name the block in the failure. Blocks are bash and do not apply to `tclaude ask`, which execs an argv with no shell. includes is an ordered array of other profiles composed first. On macOS, darwin_disable_keychain_write=true removes the automatic ~/Library/Keychains write grant for all harnesses in tclaude’s sandbox; this may prevent saving or refreshing vendor/provider login credentials. Omitted or false keeps the automatic grant. Any included or applied profile opting out wins; explicit filesystem grants still apply. On macOS, optional darwin_allow_mach_register=true adds Mach service-registration authority to the tclaude-owned Seatbelt sandbox for multi-process browser/XPC compatibility; it cannot affect Claude Code or Codex built-in sandboxes and broadens every process in tclaude’s sandbox. New network drafts use baseline "deny", "allow", or "inherit". Packs (stable built-in pack IDs) and manual rows need an explicit baseline; "inherit" may carry none. Under "deny", network.packs and network.allow unlock destinations, and network.deny_packs/network.deny narrow those unlocks. Under "allow", only network.deny_packs and network.deny do anything: allow packs and network.allow rows are redundant there and are dropped when the policy is materialized. Each manual row sets exactly one of host, domain (+ optional include_subdomains), cidr, or loopback, plus optional integer ports. Never copy a built-in pack\'s destinations into network.allow when its pack ID expresses the intent. network.engine optionally names HOW a discriminating rule set is enforced — "packet" (the Linux packet gateway) or "proxy" (the deny-default floor plus a tclaude-owned filtering proxy) — and is omitted to inherit; it never changes WHICH destinations are authorized, and composition takes the most explicit layer that names one rather than intersecting. Linux packet filtering always presents the harness as the invoking numeric UID/GID; other engines and platforms are unchanged. unix_sockets remains an independent object whose mode is "open", "closed", "list", or omitted/unset; its allow rows set exactly one absolute path or a bounded path_glob, and ** is forbidden. The agentd socket floor is always reachable and is not an editable row. network_access and network.mode are legacy compatibility input only; author new drafts with network.baseline/packs/allow and unix_sockets. Access-list composition is intersection, so incompatible tiers may intentionally produce an empty allow set; surface that warning but do not treat it as invalid. The daemon remains authoritative for validation, pack expansion, and launch capability outcomes.',
    'Strictness has no separate mechanism: express it as ordinary rows — a broad "deny" (commonly the home directory) plus narrower "read"/"write" rows that reopen exactly what the agent needs. tclaude implicitly reopens only the workspace/worktree, the verified Git admin paths, the profile\'s own write grants, declared agent_directories, the agentd socket, and (on Codex, when its probe requires it) the Codex executable. Everything else you must enumerate: the harness state directory, the language runtime, and the toolchain.',
    'A read/write row beneath a deny row ("reopen-under-deny") is capability-gated at launch: it requires Claude Code sandbox mode "on", or Codex on Linux with the managed tclaude-agent profile and a verified split-policy probe. Claude "inherit"/"off", Codex on macOS, legacy Landlock, and raw Codex --sandbox modes are refused rather than silently running a strict-looking profile with a broad baseline. Note a bare home deny with no authored reopens is still gated this way, because tclaude adds the implicit reopens above.',
    'Pitfalls to raise with the human before proposing a home-wide deny. Home-level dotfiles (~/.gitconfig, ~/.npmrc, shell rc files) each need a row of their own — losing ~/.gitconfig costs Git its identity and credential helper. A file row reopens exactly one of them, but only under tclaude’s built-in sandbox on Linux; on any other implementation the dotfile can only be reopened by reopening the whole directory it lives in, which for a home-level dotfile means undoing the home deny, so raise that trade-off explicitly. A row may not cover a directory containing a protected root, so ~/.claude cannot be reopened wholesale (reopen specific children like ~/.claude/plugins); ~/.codex is not protected and must be reopened for managed Codex agents. Reopening toolchain CACHES is not enough to build — the toolchain BINARIES (often under a version-manager root such as ~/.local/share/mise/installs) must be reopened too, or they become "command not found" despite being on $PATH. tclaude\'s own binary directory is NOT implicitly reopened; if it lives under the deny, the agent reaches the agentd socket but cannot run tclaude agent. On Linux, writes to denied paths have been observed to fail SILENTLY with exit 0 rather than erroring, so advise validating the profile on a throwaway agent before attaching real work.',
    'Protected tclaude/harness state (~/.tclaude/data, ~/.claude/sessions) is unreachable: no rule of any kind may name a path at or beneath it, and the daemon refuses a profile that tries. There is no exception mechanism — if the human asks for one, tell them the only way to work without that wall is to launch with the sandbox disabled.',
    targetName ? `This is a proposed replacement for the existing profile named "${targetName}".` : 'This is a proposed new sandbox profile.',
    `Starting draft:\n${JSON.stringify(seed, null, 2)}`,
    'Discuss the desired paths, access levels, network destinations/ports, Unix-socket posture/paths, environment names/values, included profiles, agent-owned directory variables, and profile name. Explain that target capability differs by implementation/harness/platform and the dashboard will run the authoritative prediction. Wait until the human agrees that the proposal is ready.',
    `Then write the complete profile JSON to a file and run exactly this draft handoff:\n\`tclaude agent sandbox-profiles draft --token ${token} --file <path>\``,
    'That command validates and returns the draft to the dashboard; it does NOT save anything.',
  ].join('\n\n');
}

function openSandboxProfileEditor(seed = null, options = {}) { return managementController().openSandboxProfileEditor(seed, options); }
function openSandboxProfilesManageModal() { return managementController().openSandboxProfilesManageModal(); }

const sandboxEditorOpen = () => !!document.querySelector('#sandbox-profile-editor-modal');

const sandboxDraftQueue = createSandboxDraftQueue({
  canDeliver: () => !sandboxEditorOpen(),
  deliver: ({ draft, targetName, onCreate, editorOptions }) => {
    openSandboxProfileEditor(draft.profile, { ...editorOptions, targetName, onCreate, notice: 'Agent draft loaded. Review every field, then explicitly save.' });
    toast('sandbox scribe draft ready — review and explicitly save');
    awaitSandboxEditorClose();
  },
});

// awaitSandboxEditorClose frees the review once the editor closes: a delivered
// draft holds the queue until then, and a draft that arrived while any editor
// was open waits for it. It watches only while something waits on it.
let editorWatch = null;
function awaitSandboxEditorClose() {
  if (editorWatch) return;
  editorWatch = setInterval(() => {
    if (sandboxEditorOpen()) return;
    clearInterval(editorWatch);
    editorWatch = null;
    sandboxDraftQueue.release();
  }, 500);
}

async function pollSandboxScribeDraft(token, targetName, onCreate, editorOptions) {
  const deadline = Date.now() + 30 * 60 * 1000;
  while (Date.now() < deadline) {
    try {
      const response = await fetch(`/api/sandbox-profile-drafts/${encodeURIComponent(token)}`, { credentials: 'same-origin' });
      if (response.ok) { const draft = await response.json(); const opened = sandboxDraftQueue.enqueue({ draft, targetName, onCreate, editorOptions }); if (!opened) awaitSandboxEditorClose(); if (!opened) toast(`sandbox scribe draft ready — queued for review (${sandboxDraftQueue.pendingCount()} waiting)`); return; }
      if (response.status !== 404) throw new Error((await response.text()) || `HTTP ${response.status}`);
    } catch (error) { toast(`sandbox draft handoff failed: ${error.message || String(error)}`, true); return; }
    await new Promise((resolve) => setTimeout(resolve, 1500));
  }
}

// summonSandboxScribe starts the sandbox scribe through Get help's shared
// summon (tcl-3xsqgz): the operator confirms its draft-only grant, and it opens
// in its regular overlay chat window (a terminal tab without the companion).
// The draft it hands back still comes through the review queue. It answers
// the summon's result, or null when declined or failed; helperOptions are
// summonHelper's (confirm, fetchImpl) for tests.
async function summonSandboxScribe(seed, targetName = '', onCreate = null, editorOptions = {}, helperOptions = {}) {
  const token = sandboxScribeToken();
  try {
    const result = await summonHelper({
      name: SANDBOX_SCRIBE_NAME, slugs: SANDBOX_SCRIBE_SLUGS, brief: sandboxScribeBrief(token, targetName, seed),
      confirmation: {
        title: 'Grant sandbox-scribe access?',
        body: `This starts a scribe agent to design ${targetName ? `a replacement for the sandbox profile "${targetName}"` : 'a sandbox profile'} with you in its terminal. It is granted ${SANDBOX_SCRIBE_SLUGS.join(', ')}: it can hand a draft back here for you to review and save, and cannot save, apply or assign a profile.`,
        meta: SANDBOX_SCRIBE_SLUGS.join(', '),
        okLabel: 'Grant & summon',
      },
      ...helperOptions,
    });
    if (!result) return null;
    toast(`summoned ${result.name}`);
    void pollSandboxScribeDraft(token, targetName, onCreate, editorOptions);
    return result;
  } catch (error) {
    openSandboxProfileEditor(seed, { ...editorOptions, targetName, onCreate, notice: `Could not summon sandbox scribe: ${error.message || String(error)}` });
    toast(error.message || String(error), true);
    return null;
  }
}

function bindSandboxProfilesUI() {
  document.querySelector('#sandbox-profiles-manage-open')?.addEventListener('click', openSandboxProfilesManageModal);
}

export { bindSandboxProfilesUI, loadSandboxProfiles, openSandboxProfilesManageModal, openSandboxProfileEditor, summonSandboxScribe };
