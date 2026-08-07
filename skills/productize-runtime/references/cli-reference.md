# CLI Command Reference

Complete reference for all Productize CLI commands, flags, and usage examples.

## Common Flags

These flags are shared by `tasks run`, `exec`, and `reviews fix`:

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--ide` | string | `codex` | ACP runtime: claude, codex, copilot, cursor-agent, droid, gemini, opencode, pi |
| `--model` | string | per-IDE | Model override (codex/droid=gpt-5.5, claude=opus, copilot=claude-sonnet-4.6, cursor-agent=composer-1, opencode/pi=anthropic/claude-opus-4-6, gemini=gemini-2.5-pro) |
| `--reasoning-effort` | string | | Reasoning effort: low, medium, high, xhigh |
| `--add-dir` | string[] | | Additional directories for ACP runtimes (claude and codex only; repeatable or comma-separated) |
| `--auto-commit` | bool | false | Include automatic commit instructions at task/batch completion |
| `--dry-run` | bool | false | Generate prompts without running IDE tool |

---

## Setup & Config

### `productize onboard existing`

Perform complete first-time integration for a repository that already contains
code, documentation, or conventions.

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `[path]` | string | discovered project root | Explicit repository or subproject root |
| `--agent`, `-a` | string[] | | One target agent/editor per occurrence; repeat for several |
| `--all-agents` | bool | false | Explicitly install for every supported agent/editor |
| `--global`, `-g` | bool | false | Install agent assets in user scope |
| `--copy` | bool | false | Copy rather than symlink installed assets |
| `--core-only` | bool | false | Install only core workflow skills |
| `--no-tactical` | bool | false | Compatibility alias for `--core-only` |
| `--skip-setup` | bool | false | Skip agent asset installation |
| `--skip-register` | bool | false | Skip daemon startup and workspace registration |
| `--name` | string | | Workspace display name |
| `--exclude` | string[] | | Repository-relative inventory exclusion; repeatable |
| `--dry-run` | bool | false | Preview without files, installation, daemon startup, or registration |
| `--force` | bool | false | Replace unmarked generated knowledge targets only |
| `--yes`, `-y` | bool | false | Accept the complete non-interactive plan |
| `--format` | string | text | Output format: text or json |

```
productize onboard existing --agent codex
productize onboard existing ../my-app --agent claude --dry-run
productize onboard existing --agent codex --yes --format json
```

The command reports `ready`, `needs_review`, or `blocked`, structured repository
coverage diagnostics, and the exact next action. It is deterministic and does
not invoke an AI model.

JSON uses `schema_version: 1` and includes `workspace_root`, `root_resolution`,
`inventory`, `knowledge`, `setup`, `workspace_registration`, `diagnostics`, and
`next_actions`. Step statuses are `planned`, `current`, `changed`, `skipped`,
`needs_review`, or `failed`. Exit codes are `0` for ready/feasible dry-run, `1`
for selection/protection/review, and `2` for operational or output failures.

### `productize init existing`

Create or refresh Productize project knowledge without setup or registration.

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `[path]` | string | current workspace | Repository root to scan |
| `--dry-run` | bool | false | Preview generated project knowledge without writing files |
| `--exclude` | string[] | | Repository-relative scan exclusion; repeatable |
| `--force` | bool | false | Overwrite existing unmarked project knowledge files |
| `--format` | string | text | Output format: text or json |

```
productize init existing
productize init existing ../my-app --dry-run
productize init existing --format json
```

Creates or refreshes `.productize/project/context.md`, `conventions.md`, `architecture.md`,
`decisions.md`, and `constraints.md`. These five files are generated read models
owned only when they carry the `productize:project-knowledge` marker. Keep
human-authored additions in `.productize/project/manual.md`, which refresh does
not overwrite. The command is deterministic and does not invoke an AI model.

### `productize setup`

Install the Productize skill catalog into explicitly selected target agents plus any setup assets shipped by enabled extensions.

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--agent`, `-a` | string[] | | One target agent/editor per occurrence (repeatable) |
| `--skill`, `-s` | string[] | | Setup skill name to install (repeatable) |
| `--global`, `-g` | bool | false | Install to user directory instead of project |
| `--copy` | bool | false | Copy files instead of symlinking |
| `--list`, `-l` | bool | false | List setup assets without installing |
| `--doctor` | bool | false | Inspect setup targets and drift without installing |
| `--format` | string | text | Output format for `--doctor`: text or json |
| `--yes`, `-y` | bool | false | Skip confirmation prompts |
| `--all-agents` | bool | false | Explicitly install to every supported agent/editor destination |
| `--all` | bool | false | Deprecated: setup installs all skills by default; also skips prompts only when an agent target is explicit |

```
productize setup
productize setup --list
productize setup --doctor --agent codex --format json
productize setup --agent codex --agent claude --skill create-prd --yes
productize setup --all-agents --yes
productize setup --agent cursor --global --copy --yes
```

Non-interactive setup requires an explicit target via `--agent <name>` or
`--all-agents` so Productize does not install into multiple agent directories
without clear user intent.

Interactive setup selects one agent. A default exists only when exactly one
agent is detected. Repeated `--agent` flags are required for multiple targets;
comma-separated lists are rejected, and `--agent` cannot be combined with
`--all-agents`. OpenCode and Codex share `.agents/skills`; Claude Code uses
`.claude/skills`. Confirmation lists exact unique directories before writes.

### `productize setup cleanup`

Conservatively remove old Productize-managed agent skill targets while retaining
one or more desired agents.

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--keep-agent` | string[] | | Agent target to retain; repeatable |
| `--global`, `-g` | bool | false | Clean global instead of project targets |
| `--dry-run` | bool | false | Preview without mutations |
| `--yes`, `-y` | bool | false | Skip the cleanup confirmation |
| `--format` | string | text | Output format: text or json |

Cleanup removes only manifest-owned content matching its installed checksum, or
legacy Productize symlinks/exact copies. It preserves drifted, unknown, and
user-owned content for review. It never removes shared `.productize` metadata.

### `productize upgrade`

Update the Productize CLI to the latest release. No flags.

---

## Workflow Execution

### `productize tasks run`

Execute PRD task files from a workflow directory through the shared daemon.
The default concurrency of one preserves sequential execution.

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--name` | string | | Task workflow name (resolves to `.productize/tasks/<name>`) |
| `--concurrent` | int | 1 | Maximum dependency-ready tasks to execute concurrently; must be positive |
| `--include-completed` | bool | false | Include tasks already marked as completed |
| `--format` | string | text | Output format: text, json, raw-json |
| `--skip-validation` | bool | false | Skip task metadata preflight check |
| `--force` | bool | false | Continue after validation fails in non-interactive mode |
| `--attach` | string | auto | Attach mode: auto, stream, detach |
| `--stream` | bool | false | Force textual stream attach mode |
| `--detach` | bool | false | Start the run without attaching a client |
| `--task-runtime` | string[] | | Per-task runtime override rules |
| `--verify-command` | string | | Shell command used to verify integrated parallel task changes |
| + common flags | | | `--ide`, `--model`, `--reasoning-effort`, `--add-dir`, `--auto-commit`, `--dry-run` |

Text mode uses the human-readable workflow watcher. JSON streams lean JSONL
events, and raw JSON streams canonical event envelopes. For local parallel
dry-run, both machine-readable formats emit one schema-versioned plan object.

```
productize tasks run multi-repo --ide claude
productize tasks run multi-repo --concurrent 3 --verify-command "make verify"
productize tasks run --name multi-repo --ide codex --auto-commit
productize tasks run multi-repo --stream
```

Task batch size remains fixed at one. `--detach` affects client presentation
only; it does not change scheduling or isolation. Parallel execution requires a
verification command unless Productize discovers a Make `verify` target, Node
`verify`/`test` script, Go module, or Rust workspace. Verification is enforced
after every merged wave and before finalization. Parallel dry-run is local and
read-only and does not start the daemon or create Git resources. Parallel task
runs reject `--add-dir` because external directories are not worktree-isolated.

### `productize exec [prompt]`

Execute a single ad hoc prompt through the ACP runtime. Provide prompt as argument, via `--prompt-file`, or stdin.

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--agent` | string | | Reusable agent from `.productize/agents` or `~/.productize/agents` |
| `--prompt-file` | string | | Path to a file containing the prompt text |
| `--format` | string | text | Output format: text, json, raw-json |
| `--verbose` | bool | false | Emit operational runtime logs to stderr |
| `--persist` | bool | false | Save artifacts under `~/.productize/runs/<run-id>/` |
| `--extensions` | bool | false | Enable executable extensions for this run |
| `--run-id` | string | | Resume a previously persisted session |
| + common flags | | | `--ide`, `--model`, `--reasoning-effort`, `--add-dir`, `--auto-commit`, `--dry-run` |

```
productize exec "Summarize the current repository changes"
productize exec --agent reviewer "Review the staged changes"
productize exec --prompt-file prompt.md --format json
cat prompt.md | productize exec
productize exec --persist "Review the latest changes"
productize exec --run-id exec-20260405-120000-000000000 "Continue"
```

---

## Review

### `productize reviews fetch`

Fetch review comments from a provider and write them into `.productize/tasks/<name>/reviews-NNN/`.

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--provider` | string | | Review provider name (e.g., coderabbit) |
| `--pr` | string | | Pull request number |
| `[slug]` | string | | Workflow name (positional) |
| `--name` | string | | Workflow name |
| `--round` | int | next | Review round number (default: next available) |

```
productize reviews fetch my-feature --provider coderabbit --pr 259
productize reviews fetch --name my-feature --provider coderabbit --pr 259 --round 2
productize reviews fetch --name my-feature
```

By default, `reviews fetch` imports CodeRabbit review-body comments for `nitpick`, `minor`, and `major`.
Use `[fetch_reviews].nitpicks = false` in `.productize/config.toml` to disable that import.

### `productize reviews fix`

Process review issue files and dispatch agents to remediate feedback.

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `[slug]` | string | | Workflow name (positional) |
| `--name` | string | | Workflow name |
| `--round` | int | latest | Review round number (default: latest existing) |
| `--reviews-dir` | string | | Path to a review round directory |
| `--batch-size` | int | 1 | Number of file groups per batch |
| `--include-resolved` | bool | false | Include already-resolved issues |
| `--concurrent` | int | 1 | Number of batches to process in parallel |
| `--attach` | string | auto | Attach mode: auto, stream, detach |
| `--stream` | bool | false | Force textual stream attach mode |
| `--detach` | bool | false | Start the run without attaching a client |
| + common flags | | | `--ide`, `--model`, `--reasoning-effort`, `--add-dir`, `--auto-commit`, `--dry-run` |

```
productize reviews fix my-feature --ide codex --concurrent 2 --batch-size 3
productize reviews fix --name my-feature --round 2
productize reviews fix --reviews-dir .productize/tasks/my-feature/reviews-001
productize reviews fix --name my-feature
```

---

## Utilities

### `productize tasks validate`

Validate task file metadata before execution.

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--name` | string | | Workflow name |
| `--tasks-dir` | string | | Path to tasks directory |
| `--format` | string | | Output format |

```
productize tasks validate --name my-feature
```

### `productize sync`

Reconcile authored workflow artifacts under `.productize/tasks/` into
`~/.productize/db/global.db`, then refresh canonical project knowledge.

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--root-dir` | string | `.productize/tasks` | Workflow root to scan |
| `--name` | string | | Restrict to one workflow |
| `--tasks-dir` | string | | Restrict to one directory |
| `--format` | string | text | Output format: text or json |

```
productize sync
productize sync --name my-feature
```

Text output reports `Project knowledge status: current|degraded`, the source
checksum when present, and every updated, unchanged, skipped, or warning entry.
JSON includes the optional `project_knowledge` object with `updated`,
`unchanged`, `skipped`, `warnings`, `source_checksum`, `degraded`, `inventory`,
`diagnostics`, and `imported_repository_adrs`. Resolve
warnings and run sync again to retry a degraded refresh.

### `productize archive`

Move workflows that synced daemon state marks as complete to
`.productize/tasks/_archived/<timestamp>-<name>`, then refresh canonical project
knowledge from active and archived workflows.

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--root-dir` | string | `.productize/tasks` | Workflow root to scan |
| `--name` | string | | Restrict to one workflow |
| `--tasks-dir` | string | | Restrict to one directory |
| `--format` | string | text | Output format: text or json |

```
productize archive
productize archive --name my-feature
```

Archive can succeed while its derived knowledge refresh is degraded. Text and
JSON report the same project-knowledge status and fields as `productize sync`;
the next sync retries and repairs stale knowledge after warnings are resolved.

### `productize migrate`

Convert legacy XML-tagged artifacts to YAML frontmatter format.

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--root-dir` | string | `.productize/tasks` | Workflow root to scan |
| `--name` | string | | Restrict to one workflow |
| `--tasks-dir` | string | | Restrict to one directory |
| `--reviews-dir` | string | | Restrict to one review round |
| `--dry-run` | bool | false | Plan without writing |

```
productize migrate
productize migrate --dry-run
productize migrate --name my-feature
```

---

## Agent Management

### `productize agents list`

List all resolved reusable agents (workspace and global). No flags.

### `productize agents inspect <name>`

View detailed agent definition, runtime defaults, and MCP servers for a named agent.

---

## Extensions

### `productize ext list`

List all extensions across all scopes. No flags.

### `productize ext inspect <name>`

View extension details including capabilities and status.

### `productize ext install <source>`

Install an extension from a local path or GitHub repo archive.

```bash
productize ext install ./my-extension
productize ext install --yes itseffi/productize --remote github --ref v1.2.3 --subdir extensions/idea-forge
```

### `productize ext uninstall <name>`

Remove an installed extension.

### `productize ext enable <name>` / `productize ext disable <name>`

Toggle extension enablement.

### `productize ext doctor`

Diagnose extension issues and validate configurations.
