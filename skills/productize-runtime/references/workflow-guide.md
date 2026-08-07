# Workflow Guide

End-to-end walkthrough of the Productize development pipeline from setup through archive.

## Prerequisites

1. **Install Productize.** Ensure the `productize` binary is available in the system PATH.
2. **Onboard an existing project.** Run `productize onboard existing --agent codex`; this includes project-scoped setup. For a new repository or manual installation control, run `productize setup --agent codex` instead. Interactive setup/onboarding selects one agent; repeat `--agent` only when several targets are intentional.
3. **Install optional ideation extension when needed.** To use `/idea-forge`, run `productize ext install --yes itseffi/productize --remote github --ref <tag> --subdir extensions/idea-forge`, then `productize ext enable idea-forge`, then `productize setup` again.
4. **Configure workspace (optional).** Create `.productize/config.toml` to set default IDE, model, and other preferences. Read `config-reference.md` for all fields.

## Phase 0: Existing Project Onboarding

**Command:** `productize onboard existing [path] --agent <name>`

Use before PRD creation when the repository already has meaningful structure,
docs, conventions, or prior Productize workflows.

1. Run onboarding anywhere inside the repository, or pass an explicit path.
2. Review the root-resolution evidence, Knowledge Coverage, and any diagnostics.
3. Productize installs the selected agent assets and registers the workspace.
4. Productize also refreshes knowledge after a successful `productize sync`
   and after `productize archive` moves a workflow.

**Output:** `context.md`, `conventions.md`, `architecture.md`, `decisions.md`,
and `constraints.md`.

The command is deterministic and does not invoke an AI model. Use
`productize init existing` as the lower-level knowledge-only refresh. These five files
are generated read models owned only when they carry the
`productize:project-knowledge` marker. Put human-authored additions in
`.productize/project/manual.md`; refresh never owns that file. Every lifecycle
authoring skill reads all five generated files when present, plus `manual.md`
when present. Product-facing idea and PRD artifacts treat technical knowledge as
feasibility and constraint context rather than implementation content.

## Phase 1: Ideation (Optional)

**Skill:** `/idea-forge [feature-idea]`

Use when a raw idea needs structured exploration before committing to a PRD.

Install flow: `productize ext install --yes itseffi/productize --remote github --ref <tag> --subdir extensions/idea-forge` -> `productize ext enable idea-forge` -> `productize setup`

1. Invoke `/idea-forge` inside an agent session with the feature idea.
2. Answer 3-6 clarifying questions (one per message, multiple-choice preferred).
3. The skill runs parallel codebase exploration and web research.
4. A business analyst persona evaluates viability with KPIs and scoring.
5. A advisor debate (3-5 advisors from the extension-shipped advisor agents) challenges scope and surfaces risks.
6. A product strategist scans for higher-leverage alternatives.
7. Review and approve the draft idea spec.
8. Output: `.productize/tasks/<slug>/_idea.md` + ADRs.

**Skip when:** The requirements are already well-understood and a PRD can be written directly.

## Phase 2: Requirements

**Skill:** `/create-prd [feature-name-or-idea] [idea-file]`

1. Invoke `/create-prd` with the feature name. If `_idea.md` exists, it is used as primary context.
2. The skill runs parallel codebase and market research.
3. Answer clarifying questions focused on WHAT and WHY (not HOW).
4. Choose from 2-3 product approaches. An ADR is created for the decision.
5. Review and approve the complete PRD draft.
6. Output: `.productize/tasks/<slug>/_prd.md` + ADRs.

**Key rule:** The PRD describes user capabilities and business outcomes only. No databases, APIs, frameworks, or architecture.

## Phase 3: Technical Design

**Skill:** `/create-techspec [feature-name]`

1. Invoke `/create-techspec` with the feature name.
2. The skill reads the existing `_prd.md` and explores the codebase architecture.
3. Answer technical clarifying questions.
4. Technical ADRs are created for architecture decisions.
5. Review and approve the TechSpec draft.
6. Output: `.productize/tasks/<slug>/_techspec.md` + ADRs.

**Contains:** System architecture, data models, core interfaces, API design, development sequencing.

## Phase 4: Task Decomposition

**Skill:** `/create-tasks [feature-name]`

1. Invoke `/create-tasks` with the feature name.
2. The skill loads the PRD and TechSpec, then breaks them into granular tasks.
3. Review the proposed task breakdown.
4. Task files are generated with YAML frontmatter: `status`, `title`, `type`, `complexity`, `dependencies`.
5. Tasks are enriched with codebase patterns and implementation context.
6. Validation runs via `productize tasks validate`.
7. Output: `task_01.md` through `task_N.md`, `_tasks.md` master list.

**Task types:** `frontend`, `backend`, `docs`, `test`, `infra`, `refactor`, `chore`, `bugfix`. Custom types can be registered in `.productize/config.toml` under `[tasks].types`.

## Phase 5: Execution

**Command:** `productize tasks run <slug> --ide <runtime>`

1. Productize reads task files from `.productize/tasks/<slug>/` in order, respecting dependencies.
2. The CLI auto-starts the home-scoped daemon when needed and starts the run through daemon transport.
3. For each pending task, Productize constructs a prompt including the five
   canonical project knowledge documents, task spec, PRD, TechSpec, ADRs, and
   workflow memory.
4. The configured ACP runtime executes the task using the `execute-task` skill.
5. Each task: read spec -> implement -> validate with `final-verify` -> update tracking -> optional commit.
6. Workflow memory is maintained across tasks via `workflow-memory`.

**Key flags:**
- `--concurrent N` -- execute up to `N` dependency-ready tasks concurrently; defaults to one.
- `--auto-commit` -- create a local commit after each task completes cleanly.
- `--dry-run` -- generate prompts without running the IDE tool.
- `--include-completed` -- re-process tasks already marked as completed.
- `--verify-command "make verify"` -- set the integrated-run verification command when no standard target is discoverable.

**Attach mode:** In interactive terminals, `tasks run` streams textual run observation by default; use `--stream`, `--detach`, or `--attach` to control whether the command follows the run or returns immediately. Attach mode is independent of concurrency.

**Parallel safety:** Concurrency greater than one requires a clean Git-root
checkout and uses one Productize-owned worktree per ready task. Successful task
branches merge in dependency order, shared memory is rebuilt between waves, and
verification is enforced after each wave and before the final fast-forward.
Failed worktrees are retained, while verified completed tasks are finalized so
reruns skip them. Parallel dry-run performs read-only local planning.

## Phase 6: Review

Two paths are available:

### Path A: Manual AI Review

**Skill:** `/review-round [feature-name]`

Invoke inside an agent session. The skill performs a comprehensive code review of the implementation and generates issue files under `.productize/tasks/<slug>/reviews-NNN/`.

### Path B: External Provider Review

**Command:** `productize reviews fetch <slug> --provider coderabbit --pr <N>`

Fetches review comments from an external provider (currently CodeRabbit) and writes them as issue markdown files under `reviews-NNN/`.

**Both paths produce:** `issue_*.md` files with YAML frontmatter containing round metadata (`provider`, `pr`, `round`, `round_created_at`) plus issue metadata (`status`, `severity`, `file`, `line`).

## Phase 7: Remediation

**Command:** `productize reviews fix <slug> --ide <runtime>`

1. Productize reads issue files from the latest (or specified) review round.
2. For each batch of issues, the configured ACP runtime executes the `fix-reviews` skill.
3. Each issue is triaged (valid/invalid), fixed if valid (in severity order), and verified with `final-verify`.
4. Issue file frontmatter is updated: `pending` -> `valid`/`invalid` -> `resolved`.

**Key flags:**
- `--concurrent <N>` -- process N batches in parallel.
- `--batch-size <N>` -- group N file scopes per batch.
- `--include-resolved` -- re-process already-resolved issues.

**Iterate:** Repeat phases 6-7 until all reviews are clean, then merge.

## Phase 8: Archive

**Command:** `productize archive --name <slug>`

Moves fully completed workflows from `.productize/tasks/<slug>/` to `.productize/tasks/_archived/<timestamp>-<slug>/`.

**Eligibility:** Run `productize sync` first. Archive eligibility is computed from synced daemon state: all task items must be completed and all synced review issues must be resolved.

After the move, Productize refreshes project knowledge from active and archived
ADRs and durable shared workflow memory. Accepted, deprecated, and superseded
ADRs are promoted; proposed ADRs are excluded. This preserves durable decisions
for future workflows.

Sync or archive can still succeed when its derived knowledge refresh reports a
degraded result. Text output prints protected/skipped paths and warnings. JSON
includes an optional `project_knowledge` object with `updated`, `unchanged`,
`skipped`, `warnings`, `source_checksum`, and `degraded`. Resolve the warning and
run `productize sync` again to retry and repair stale knowledge.

## Ad Hoc Execution

**Command:** `productize exec [prompt]`

Execute a single prompt outside the pipeline workflow.

- **Reusable agents:** `productize exec --agent reviewer "Review the staged changes"` invokes a named agent.
- **Persistence:** `--persist` saves session artifacts. Resume with `--run-id <id>`.
- **Output formats:** `--format text` (default), `json` (lean JSONL), `raw-json` (full event stream).

## Workflow Memory

The `workflow-memory` skill maintains two tiers of context during task execution:

| File | Purpose |
| --- | --- |
| `.productize/tasks/<slug>/memory/MEMORY.md` | Shared cross-task memory: architecture decisions, discovered patterns, open risks, handoffs |
| `.productize/tasks/<slug>/memory/task_NN.md` | Per-task memory: objective snapshot, files touched, errors hit, next steps |

- Memory files are scaffolded before task execution and updated during the run.
- Agents read both files as mandatory context before editing code.
- Promotion from task to shared memory requires: needed by other tasks, durable across runs, and not derivable from existing artifacts.
- Auto-compaction triggers when files exceed size limits.

## Architecture Decision Records

ADRs are created during ideation, PRD, and TechSpec phases to document significant decisions.

- **Location:** `.productize/tasks/<slug>/adrs/adr-NNN.md` (zero-padded 3-digit numbers).
- **Structure:** YAML metadata (`kind`, `status`, `date`, `supersedes`) followed
  by the human-readable Status, Date, Context, Decision, Alternatives Considered,
  and Consequences sections retained for backward compatibility.
- **Metadata:** `kind` is `architecture`, `product`, `scope`, or `technical`;
  `status` is `proposed`, `accepted`, `deprecated`, or `superseded`;
  `supersedes` is a YAML list of ADR references such as `ADR-001`.
- **Identity:** Promotion qualifies the ADR number with its workflow, so ADRs in
  different workflows remain distinct in canonical project knowledge.
- **Referenced by:** PRDs, TechSpecs, and idea specs include an "Architecture Decision Records" section linking to all ADRs.
