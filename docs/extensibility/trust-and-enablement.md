# Trust and enablement

Productize has no marketplace and no trust tiers. Trust is local: you review the capabilities an extension requests and decide, on your own machine, whether to enable it. This page covers where extensions are discovered, which one wins on a name collision, and how enablement is recorded.

## Discovery scopes

| Scope | Location | Default state |
| ----- | -------- | ------------- |
| bundled | embedded in the Productize binary | **enabled** |
| user | `~/.productize/extensions/<name>/` | **disabled** |
| workspace | `<root>/.productize/extensions/<name>/` | **disabled** |

Discovery is separate from enablement. A user or workspace extension is found and listed by `ext list`, but it does not run until you enable it.

## Precedence

When the same name exists in more than one scope, the effective one is:

```
workspace > user > bundled
```

`productize ext inspect <name>` shows the winning manifest and notes anything it overrode. This applies to executable extensions, provider overlays, and skill/agent packs alike.

## Why user and workspace start disabled

Cloning a repository should not silently activate code from `.productize/extensions/` on another developer's machine. Keeping user and workspace extensions disabled by default makes discovery reproducible across machines while requiring explicit operator consent before anything runs.

## Enablement state

Enable/disable is machine-local and stored as state files under your home directory — never in the workspace repository:

| Scope | State file |
| ----- | ---------- |
| user | `~/.productize/extensions/<name>/.productize-state.json` |
| workspace | `~/.productize/state/workspace-extensions.json` (keyed by normalized workspace root) |

```bash
productize ext enable my-ext     # flip on, this machine only
productize ext disable my-ext    # flip off
```

Because enablement state lives under your home directory rather than in the repository, enabling an extension in your checkout does not enable it for a teammate who clones the same repo.

## Install origin

`productize ext install` records where an extension came from in `.productize-origin.json` inside the extension directory:

| Field | Meaning |
| ----- | ------- |
| `remote` | `local` or `github` |
| `repository` | source repo (for GitHub installs) |
| `ref` | branch, tag, or commit |
| `subdir` | extension subdirectory inside the source |
| `resolved_source` | the concrete resolved source |
| `installed_at` | install timestamp |

## The consent model

Security is capability-based plus local operator consent — there are no remote trust signals to lean on. The review points are:

1. **Install** prints the capabilities the manifest requests. Read them before confirming.
2. **Enable** is a deliberate, machine-local action. Nothing executable runs until you take it.

Pay particular attention to capabilities with side effects or reach: `artifacts.write`, `tasks.create`, `runs.start`, and the advisory `subprocess.spawn` / `network.egress`.

## Operator practices

- Keep enabled capabilities minimal; disable extensions you no longer use rather than leaving them on.
- Review workspace extension manifests in code review — they ship in the repo.
- Run `productize ext doctor` after adding provider or skill/agent-pack declarations.
- Inspect `~/.productize/runs/<run-id>/run.db` to see which hooks ran, which Host API methods were called, and which capabilities were exercised.
