# Skills & the catalog

Skills are the unit of reusable knowledge in Productize. Each one is a self-contained Markdown bundle that teaches your AI agent how to do a specific thing — write a PRD, run a competitive analysis, apply a review gate. Productize ships 262 of them, embedded directly in the binary, and `productize setup` installs them into the AI agents you use.

## Anatomy of a skill

A skill is a directory with a `SKILL.md` and optional supporting files:

```
skills/<name>/
├── SKILL.md            # frontmatter + instructions (required)
├── references/         # protocols, checklists, deeper guidance (optional)
├── templates/          # output templates the skill fills in (optional)
└── agents/             # per-provider agent interface configs, e.g. openai.yaml (optional)
```

`SKILL.md` starts with YAML frontmatter:

```yaml
---
name: create-prd
description: Turn a feature idea into a Product Requirements Document.
tier: core
---

# instructions the agent follows when the skill is invoked…
```

| Field | Purpose |
|-------|---------|
| `name` | The identifier you invoke in your agent. |
| `description` | One line shown in catalogs and pickers. |
| `tier` | `core` or `tactical` — controls what `setup` installs. |

## Tiers

Skills are split into two tiers so you can choose how much to install:

- **Core** — the spine of the workflow. The actual core set (from `SkillCatalogTier` in `internal/setup/catalog_export.go`) is: the lifecycle skills `create-prd`, `create-techspec`, `create-tasks`, `execute-task`, `review-round`, `fix-reviews`, `final-verify`, and `workflow-memory`; the review gates `productize-product-review`, `productize-design-review`, `productize-eng-review`, `productize-qa`, `productize-dx-review`, `productize-comms-review`, `productize-release`, and `productize-docs`; and the orchestration skills `productize`, `productize-0-1`, `productize-operate`, `productize-grow`, `productize-autoplan`, and `productize-thesis-review`. Always installed, including with `--core-only`.
- **Tactical** — everything else: the broad library of domain advisors and analyses across product, design, research, QA, growth, metrics, finance, and engineering. Installed by default; skip them with `--no-tactical` (an alias for `--core-only`).

By default, `productize setup` installs the **full skill catalog** into one
interactively selected agent target. It does not populate every detected agent
directory. Narrow the skills or explicitly broaden the agent targets with:

```bash
productize setup --agent codex      # explicit target for non-interactive installs
productize setup --core-only        # core tier only
productize setup --skill create-prd --skill create-tasks   # specific skills
productize setup --list             # preview the resolved catalog
productize setup --doctor --agent codex --format json
productize setup --agent codex --agent claude-code   # exactly two agent targets
productize setup --all-agents --yes                  # every target, explicit only
```

OpenCode and Codex use the shared `.agents/skills` discovery directory; Claude
Code uses `.claude/skills`. Repeated targets that share a physical directory are
deduplicated. Use `productize setup cleanup --keep-agent <name> --dry-run` to
inspect old Productize-managed targets before removing them.

## The effective catalog

At setup time Productize resolves an **effective catalog** — the bundled skills plus any installed [extensions](extensibility/index.md), with conflicts resolved deterministically (core skills and higher-precedence sources win). The result is written to:

- `~/.productize/catalog/skills.json` — global install
- `.productize/catalog/skills.json` — project install

Setup also records cleanup-only ownership metadata in
`setup-ownership.json` beside that catalog. It contains scope, agent, skill,
relative target, materialization mode, and installed-content checksum; it is not
a second skill store.

This catalog is what your agents read to discover available skills. It's plain JSON; inspect it any time to see exactly what's installed and where each skill came from (bundled vs. extension).

## How agents use skills

Productize provides one front-door routing skill, `/productize`, and keeps tactical
skills behind that operator surface for normal users. Once installed, skills live
in your agent's own skills directory (symlinked by default, or copied with
`--copy`). Your agent (Claude Code, Codex, Cursor, …) discovers the `SKILL.md`
files and exposes them. Start with `/productize build <request>` unless you know
the exact lifecycle skill you need.

## Writing your own skill

1. Create `skills/<name>/SKILL.md` (or put it in an extension) with `name`, `description`, and `tier` frontmatter.
2. Add `references/` or `templates/` if the skill needs supporting material.
3. Run `productize setup --list` to confirm it resolves into the catalog.
4. Run `productize setup` and select one agent, or pass explicit repeated `--agent` flags.

To distribute skills to others, package them as an [extension](extensibility/index.md).
