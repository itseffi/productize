# The lifecycle workflow

Productize turns AI-assisted development into a repeatable pipeline. Each stage produces a versioned artifact under `.productize/tasks/<slug>/`, so the process is reviewable, resumable, and reproducible.

```
onboard existing ─▶ idea ─▶ create-prd ─▶ create-techspec ─▶ create-tasks ─▶ tasks run ─▶ reviews fetch/fix/watch ─▶ archive
                          └────────── inside your AI agent ──────────┘    └──────────── productize CLI + daemon ────────────┘
```

The split matters:

- **Authoring stages** (PRD, tech spec, tasks) run as **skills inside your AI agent** (Claude Code, Codex, …). Your agent does the reasoning; the skills give it the method and the output format.
- **Execution & review stages** run through the **Productize CLI and daemon**, which drive your agent over ACP to do the actual work.

---

## 0. Onboard an existing project

For an existing repository, start with the complete integration workflow:

```bash
productize onboard existing --agent codex
```

This finds the project root, inventories existing packages and documentation,
generates project knowledge, installs Productize for the selected agent, and
registers the workspace. It is deterministic and does not invoke an AI model.
Use `--dry-run` to preview the complete operation without writing files,
installing assets, or starting the daemon.

The knowledge step writes:

```
.productize/project/
├── context.md
├── conventions.md
├── architecture.md
├── decisions.md
├── constraints.md
└── manual.md          # optional, human-authored additions
```

The first five files are canonical generated read models. Productize rewrites
only files carrying its `productize:project-knowledge` marker; put durable
human-authored additions in `manual.md`. Idea, PRD, TechSpec, task-generation,
and task-execution workflows read all five canonical files when present, plus
`manual.md` when present. PRD and idea authoring use technical knowledge only
to understand feasibility and constraints, not to leak implementation details
into business artifacts.

`productize init existing` remains available as the lower-level knowledge-only
refresh command. A successful
`productize sync` also refreshes them after cataloging on-disk workflow artifacts,
and `productize archive` refreshes them after moving the workflow so durable ADRs
and shared memory survive archival. Use `--dry-run` to preview adoption output;
use `--force` only to migrate intentionally replaceable legacy files into
Productize ownership.

---

## Alternative for new repositories: install skills manually

```bash
productize setup
```

This lower-level command is useful for new repositories or when setup must be
managed separately. Interactive setup selects one agent and shows the exact
directories before confirmation. Use repeated `--agent` flags for several
targets or explicit `--all-agents` for every supported target. `onboard existing`
uses the same selection contract and already performs project-scoped setup.

To remove old Productize-managed agent directories without deleting drifted or
user-owned content, run `productize setup cleanup --keep-agent <name> --dry-run`,
then rerun with `--yes` after reviewing the plan.

---

## 1. PRD — `create-prd`

Invoke `create-prd` in your agent with a feature name (and optionally an idea file). The skill drives codebase + web research, asks you clarifying questions, and explores multiple product approaches before writing:

```
.productize/tasks/<slug>/
├── _prd.md          # the product requirements document
└── adrs/            # architecture/decision records captured along the way
```

## 2. Tech spec — `create-techspec`

`create-techspec` reads the PRD and produces the technical design:

```
.productize/tasks/<slug>/_techspec.md
```

## 3. Task breakdown — `create-tasks`

`create-tasks` decomposes the tech spec into an ordered, metadata-rich task list:

```
.productize/tasks/<slug>/_tasks.md
```

Each task carries frontmatter (type, dependencies, priority) that the runner uses to schedule and route work.

Validate before running:

```bash
productize tasks validate
```

---

## 4. Execute — `productize tasks run`

```bash
productize tasks run <slug>
```

The daemon executes each task by driving your chosen agent over ACP. Useful flags:

- `--concurrent N` to run up to `N` dependency-ready tasks in parallel. The default is `1`; task batch size remains one.
- `--attach stream` to watch live, or `--detach` to run in the background (re-attach later with `productize runs watch <run-id>`).
- `--verify-command "make verify"` to specify the integration verification command when Productize cannot discover one.
- `--include-completed` to re-run tasks already marked done; `--skip-validation` or `--force` to bypass the metadata preflight.
- `--task-runtime type=frontend,ide=codex,model=gpt-5.5` to route a task type to a specific agent/model. Defaults also live in `[tasks.run].task_runtime_rules` in config.

With concurrency greater than one, Productize validates the task dependency
graph, requires a clean Git-root checkout, and gives every ready task its own
branch and Productize-owned worktree. It merges successful tasks in stable task
order, rebuilds shared workflow memory, and executes the verification command
after every wave and before a safe final fast-forward. Failed worktrees remain
available for inspection; verified partial successes are finalized so the next
run does not repeat them. Parallel `--dry-run` is local and read-only.

---

## 5. Review & remediate — `productize reviews`

Once you open a PR and a reviewer (human or a bot like CodeRabbit) leaves feedback:

```bash
productize reviews fetch <slug> --pr 123     # import feedback as review round NNN
productize reviews list <slug>               # see the summary
productize reviews fix <slug> --round 1      # auto-remediate the round
```

Review rounds are stored as `.productize/tasks/<slug>/reviews-001/`, `reviews-002/`, …

To close the loop hands-free until the PR is clean:

```bash
productize reviews watch <slug> --until-clean --auto-push
```

`watch` polls for new feedback, fixes each round, and (optionally) pushes — repeating up to `--max-rounds`.

---

## 6. Archive

When a workflow is fully complete:

```bash
productize archive
```

Completed workflows move to `.productize/tasks/_archived/<timestamp>-<id>-<slug>`, keeping your active task list clean. Use `productize sync` first if you want the global DB reconciled with on-disk artifacts.

Archiving also refreshes project knowledge under `.productize/project/`, folding
durable ADR content and shared workflow memory from active and archived workflows
into `context.md`, `conventions.md`, `architecture.md`, `decisions.md`, and
`constraints.md`. Accepted, deprecated, and superseded ADRs remain visible;
proposed ADRs are not promoted. Later workflows read those documents as durable
context, so decisions made in one PRD carry forward into the next.

Project knowledge is a derived read model, so archive or sync can complete even
when its refresh is degraded. Text output reports the degraded status, every
protected/skipped file, and every warning. JSON returns the optional
`project_knowledge` result with `updated`, `unchanged`, `skipped`, `warnings`,
`source_checksum`, and `degraded`. Resolve the warning and run `productize sync`
again to retry and repair stale knowledge; refresh failures are never silent.

---

## Resuming & inspecting

- `productize runs watch <run-id>` — re-attach to a detached run.
- `productize runs purge` — clean up old terminal runs.
- `productize daemon status` — check the orchestrator is healthy.
- Everything is on disk under `.productize/` and in `~/.productize/db/global.db`; nothing is hidden in a cloud service.
