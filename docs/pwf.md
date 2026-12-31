# Portable Workflow Format (PWF)

Your team has a review process that catches bugs before release. Another team
wants to try it with their own reviewers. Send them a `.pwf` file. It carries
the steps, decisions and subprocesses. They can assign their own people and
agents before starting a [run](processes.md#running).

## Sharing a workflow

For example, send the saved template `ship-feature` to a team that calls its
reviewers `qa`.

In the dashboard:

1. In **Automations › Processes**, choose **share** on the saved template.
   Read the warnings. Choose **Use roles and share** to replace named agents
   with roles in the exported file.
2. On the other machine, open a new process in the receiving group and choose
   **↥ Import .pwf**. Read the [import review](#before-you-import).
3. Map `reviewer` to `qa`. If a local template has the same ID, choose
   **Import under new IDs** to keep both. Check the destination group before confirming.
4. Open the saved process in **Groups**. Check that the review step can find
   someone with the `qa` role.

![Share a workflow and review the incoming roles and IDs](assets/workflow-share.png)

<details markdown="1">
<summary>With commands</summary>

On the sender, replace `ship-feature` with the template ID.
`--strict` stops the export on machine-specific paths, named assignees or
validation errors. Fix those before sending the file.

```bash
tclaude agent process-templates export ship-feature --strict --assignees-to-roles
```

On the receiver, inspect the file, then review the proposed mapping.
The last command shows what would change without storing anything.

```bash
tclaude agent process-templates inspect ship-feature.pwf
tclaude agent process-templates import ship-feature.pwf --map-role reviewer=qa
```

Repeat the reviewed command with `--yes` to store the templates. To keep both
versions on a name collision, include `--rename` in the preview and the final
command. To pin the template to a group, add `--group webshop` to both.

</details>

An import saves a template. You choose when to run it and what programs to
authorize. If a local template changed while you were reading the review,
preview again before accepting.

### Before you share

Read the prompts, paths and command arguments, including those in subprocesses.
Replace private details and machine-specific paths. If a named agent has
several roles, tell the exporter which one to use:

```bash
tclaude agent process-templates export ship-feature --assignee-role checkout=dev
```

This changes the exported copy. Check for remaining names. A process run
without a group needs its named assignees, so keep that version for local use.

### Before you import

**Read the command steps before you run anything.** They can execute on your
machine. Check the [run scope](processes.md#run-scope), program profiles,
paths, prompts and [review loops](processes.md#review-loops).

| Review label | What to decide |
| --- | --- |
| `new` | Check the steps and who will do them. |
| `identical` | You already have this version. |
| `update` | Use `--rename` to keep both or `--replace` to change the current version for future runs. |
| `version` | A subprocess uses this older version. Its import leaves the current one in place. |

If the author sent a draft, fix the validation errors in the editor before
starting a run. If a role is missing, map it to one your team has.

### Shipping agents with a workflow

To include alice as the reviewer, make a [PAF](paf.md#carrying-workflows).
Add `--performer-history` only if you intend to share the conversation too.

```bash
tclaude agent process-templates export ship-feature --performer reviewer=alice
tclaude agent process-templates inspect ship-feature.paf --workflow ship-feature
```

Use the workflow import dialog for a PAF. Review the agent
[separately](paf.md#importing-what-a-file-carries).

Before you share a template, open it in the editor and follow both paths out of each decision.

![Check the decision branches in the editor before sharing a template](assets/process-open.png)

### Refusing unsigned files

By default, tclaude accepts unsigned workflows. Switch on **Refuse unsigned workflows** under [Config › Processes](dashboard-config.md#processes) if you
require a signature. A valid signature from an unknown key still passes.
Check the signing key against a trusted peer. Anyone
can type a familiar author name.

<details markdown="1">
<summary>Set the rule in config.json</summary>

```json
{"processes": {"refuse_unsigned_imports": true}}
```

The review still opens and explains why the import is refused.

</details>

## File format

### Layout

A PWF 0.1 file is a [ZIP archive](paf.md#container) with a root template and
the versions of the subprocesses it calls. For a working example, see
[ship-feature](https://github.com/tofutools/tclaude/tree/main/docs/pwf/examples/ship-feature).

| Entry | Purpose |
| --- | --- |
| [manifest.json](pwf/schema/v0.1/manifest.schema.json) | Root template, version, required features and entry checksums |
| [workflow.json](pwf/schema/v0.1/workflow.schema.json) | Summary of roles, commands, people and branches for review |
| `templates/<id>/<hash>` | The source of each template, keyed by its semantic hash |
| `README.md` | Optional instructions |
| `signatures/<key-id>.json` | Optional [signatures](paf.md#signatures) over the manifest |

<details markdown="1">
<summary>Checks for a reader</summary>

Limit the archive to 1,000 entries, 1 MiB per entry and 32 MiB uncompressed
in total. Validate the paths, sizes and hashes. Follow each subprocess from
the root and check that all referenced versions are present. Derive the
commands and required roles from the templates before trusting the summary.
PWF signatures cover `pwf-manifest-signature-v1\n` followed by the lowercase
hex SHA-256 of the exact manifest bytes.

</details>

## Versioning and compatibility

If the reader refuses a required feature, update it or ask the sender for a
compatible version. For example, a reader that can't display a loop could
miss the fact that a command runs more than once.
