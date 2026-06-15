# Capability reference

Capabilities are how an extension declares what it is allowed to do. They are listed in the manifest, confirmed by the operator at install, sent to the extension as `granted_capabilities` during `initialize`, and enforced by the runtime on every hook and Host API call.

```toml
[security]
capabilities = ["prompt.mutate", "tasks.read"]
```

The list may be empty — a pure observer that reads nothing and writes nothing needs only the `*.mutate` capability for the hook family it taps.

## How enforcement works

- The manifest **requests** capabilities.
- The operator **confirms** them at install (`ext install` prints the list).
- `initialize` sends the confirmed set as `granted_capabilities`; the extension replies with `accepted_capabilities`, which **must be a subset**. Accepting an ungranted capability fails the session.
- At runtime, a hook is gated by its family capability and is checked **before** dispatch; a Host API call is gated per method. A denied call returns JSON-RPC `-32001 capability_denied`.

Two capabilities — `subprocess.spawn` and `network.egress` — are **advisory only**. They document intent and aid the audit trail, but the OS does not sandbox them.

## The 20 capabilities

| Capability | Unlocks | Notes |
| ---------- | ------- | ----- |
| `events.read` | `on_event` delivery and `host.events.subscribe` | Also requires `supports.on_event = true` in `initialize`. |
| `events.publish` | `host.events.publish` | Emits a custom `extension.event` onto the bus. |
| `prompt.mutate` | All `prompt.*` hooks | Mutable and observe-only prompt hooks. |
| `plan.mutate` | All `plan.*` hooks | Planning-time discovery, grouping, job-prep, runtime selection. |
| `agent.mutate` | All `agent.*` hooks | Session create, resume, update, end callbacks. |
| `job.mutate` | All `job.*` hooks | Includes retry veto/delay and observe-only job callbacks. |
| `run.mutate` | All `run.*` hooks | Run lifecycle, including `run.post_shutdown`. |
| `review.mutate` | All `review.*` hooks | Used by `reviews fix` and the `reviews watch` parent run. |
| `artifacts.read` | `host.artifacts.read` | Workspace-scoped reads. |
| `artifacts.write` | `host.artifacts.write` **and** all `artifact.*` hooks | Required to intercept artifact writes, not just to call write. |
| `tasks.read` | `host.tasks.list`, `host.tasks.get` | Use instead of parsing task files yourself. |
| `tasks.create` | `host.tasks.create` | Host owns numbering and index refresh. |
| `runs.start` | `host.runs.start` | Subject to recursion-depth protection. |
| `memory.read` | `host.memory.read` | Reads Markdown-backed workflow memory. |
| `memory.write` | `host.memory.write` | Writes through the workflow-memory service. |
| `providers.register` | `[[providers.*]]` manifest entries and `RegisterReviewProvider` | Required for IDE, review, and model provider overlays. Validated at discovery/install, enforced at `initialize`. |
| `skills.ship` | `[resources] skills = [...]` | Lets the manifest ship skills into the catalog. Validated at discovery/install. |
| `agents.ship` | `[resources] agents = [...]` | Lets the manifest ship reusable agents. Validated at discovery/install. |
| `subprocess.spawn` | Declares intent to spawn child processes | **Advisory only** — not OS-enforced. |
| `network.egress` | Declares intent to make outbound network calls | **Advisory only** — not OS-enforced. |

## Guidance

- Request the smallest set that makes the extension work. The operator sees this list and may decline.
- Note the asymmetry on a few capabilities: a hook family is unlocked by its `*.mutate` capability, while the matching Host API methods need their own (`artifacts.write` covers both `artifact.*` hooks and `host.artifacts.write`; `tasks.read` covers no hooks, only Host reads).
- Keep declarative concerns (`skills.ship`, `agents.ship`, `providers.register`) separate from executable concerns when you can — it makes the requested set easier to reason about.
- Treat the two advisory capabilities as documentation, not a sandbox.
