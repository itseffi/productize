# The lifecycle workflow

Productize turns AI-assisted development into a repeatable pipeline. Each stage produces a versioned artifact under `.productize/tasks/<slug>/`, so the process is reviewable, resumable, and reproducible.

```
init existing ─▶ idea ─▶ create-prd ─▶ create-techspec ─▶ create-tasks ─▶ tasks run ─▶ reviews fetch/fix/watch ─▶ archive
                          └────────── inside your AI agent ──────────┘    └──────────── productize CLI + daemon ────────────┘
```

The split matters:

- **Authoring stages** (PRD, tech spec, tasks) run as **skills inside your AI agent** (Claude Code, Codex, …). Your agent does the reasoning; the skills give it the method and the output format.
- **Execution & review stages** run through the **Productize CLI and daemon**, which drive your agent over ACP to do the actual work.

---

## 0. Adopt an existing project

For mature repositories, start by generating durable project knowledge:

```bash
productize init existing
```

This scans repository facts without invoking an AI model and writes:

```
.productize/project/
├── inventory.md
├── context.md
├── conventions.md
├── architecture.md
└── decisions.md
```

Future PRD, TechSpec, task-generation, and task-execution prompts read these
files when present. Re-run `productize init existing` when project structure,
commands, conventions, or Productize workflow memory changes. Use `--dry-run`
to preview and `--force` only when replacing hand-written project docs is
intentional.

---

## 1. Install the skills

```bash
productize setup
```

This puts the lifecycle skills into your agent. You only do it once per project (or `--global` once per machine).

---

## 2. PRD — `create-prd`

Invoke `create-prd` in your agent with a feature name (and optionally an idea file). The skill drives codebase + web research, asks you clarifying questions, and explores multiple product approaches before writing:

```
.productize/tasks/<slug>/
├── _prd.md          # the product requirements document
└── adrs/            # architecture/decision records captured along the way
```

## 3. Tech spec — `create-techspec`

`create-techspec` reads the PRD and produces the technical design:

```
.productize/tasks/<slug>/_techspec.md
```

## 4. Task breakdown — `create-tasks`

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

## 5. Execute — `productize tasks run`

```bash
productize tasks run <slug>
```

The daemon executes each task by driving your chosen agent over ACP. Useful flags:

- `--attach stream` to watch live, or `--detach` to run in the background (re-attach later with `productize runs watch <run-id>`).
- `--include-completed` to re-run tasks already marked done; `--skip-validation` or `--force` to bypass the metadata preflight.
- `--task-runtime type=frontend,ide=codex,model=gpt-5.5` to route a task type to a specific agent/model. Defaults also live in `[tasks.run].task_runtime_rules` in config.

---

## 6. Review & remediate — `productize reviews`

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

## 7. Archive

When a workflow is fully complete:

```bash
productize archive
```

Completed workflows move to `.productize/tasks/_archived/<timestamp>-<id>-<slug>`, keeping your active task list clean. Use `productize sync` first if you want the global DB reconciled with on-disk artifacts.

Archiving also refreshes project knowledge under `.productize/project/`, folding every accepted ADR and workflow memory file — active and archived — into `decisions.md`, `architecture.md`, `context.md`, and `conventions.md`. Later workflows read those documents as durable context, so decisions made in one PRD carry forward into the next. Only documents carrying the `productize:project-knowledge` marker are rewritten; anything you hand-author is left alone and reported as a warning.

---

## Resuming & inspecting

- `productize runs watch <run-id>` — re-attach to a detached run.
- `productize runs purge` — clean up old terminal runs.
- `productize daemon status` — check the orchestrator is healthy.
- Everything is on disk under `.productize/` and in `~/.productize/db/global.db`; nothing is hidden in a cloud service.
