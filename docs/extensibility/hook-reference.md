# Hook reference

Hooks are the points in a run where Productize hands control to your extension. There are 32 of them, grouped into seven phases. Each hook belongs to a capability family and is either **mutable** or **observe-only**.

## Mutable vs observe-only

- **Mutable (M)** hooks run as a **chain ordered by priority**. Each handler gets the current payload and may return a patch; the patched value feeds the next handler and ultimately flows back into the run.
- **Observe-only (O)** hooks are dispatched **concurrently**, best-effort. Any value returned is ignored — they are taps for logging, notification, and audit.

The capability that gates a hook is checked **before** dispatch, so a hook your extension lacks the capability for is never delivered.

## Per-hook controls (manifest)

Each `[[hooks]]` entry supports:

| Field | Default | Meaning |
| ----- | ------- | ------- |
| `event` | — | A valid hook name from the tables below (required). |
| `priority` | `500` | Chain order for mutable hooks, `0`–`1000`; lower runs first. |
| `required` | `false` | If `true`, a failure in this hook **aborts the run**. |
| `timeout` | ~5s | Per-dispatch timeout. |

```toml
[[hooks]]
event = "prompt.post_build"
priority = 400
required = false
timeout = "5s"
```

## Registering handlers (SDK)

In the TypeScript SDK you can register three ways: fluent helpers (`onPromptPostBuild(...)`), the generic `handle(HOOKS.promptPostBuild, handler)`, or lifecycle methods (`onEvent`, `onHealthCheck`, `onShutdown`). The Go SDK exposes the matching `OnPromptPostBuild(...)` helpers. Payload and patch types are exported from the SDK.

---

## Plan phase — `plan.mutate`

Fires while Productize is planning a workflow run.

| Event | Kind | When it fires |
| ----- | ---- | ------------- |
| `plan.pre_discover` | M | Before issue discovery; can add extra discovery sources. |
| `plan.post_discover` | M | After discovery; can rewrite the discovered entry list. |
| `plan.pre_group` | M | Before grouping; can adjust entries. |
| `plan.post_group` | M | After grouping; can rewrite grouped batches. |
| `plan.pre_prepare_jobs` | M | Before job creation; can adjust groups. |
| `plan.pre_resolve_task_runtime` | M | The one supported seam to choose a task's effective runtime (PRD-only). |
| `plan.post_prepare_jobs` | M | After jobs are prepared; can rewrite jobs, but not their runtime fields. |

## Prompt phase — `prompt.mutate`

| Event | Kind | When it fires |
| ----- | ---- | ------------- |
| `prompt.pre_build` | M | Before prompt construction; mutates build parameters. |
| `prompt.post_build` | M | After the prompt text is built — the most common decorator hook. |
| `prompt.pre_system` | M | Before session start; mutates the system addendum. |

## Agent phase — `agent.mutate`

| Event | Kind | When it fires |
| ----- | ---- | ------------- |
| `agent.pre_session_create` | M | Mutates the create-session request. |
| `agent.post_session_create` | O | After a session is created. |
| `agent.pre_session_resume` | M | Mutates the resume request. |
| `agent.on_session_update` | O | Update tap on the live session path. |
| `agent.post_session_end` | O | Final callback when a session ends. |

## Job phase — `job.mutate`

| Event | Kind | When it fires |
| ----- | ---- | ------------- |
| `job.pre_execute` | M | Rewrites one job before execution (not its planning-chosen runtime). |
| `job.post_execute` | O | After a job completes. |
| `job.pre_retry` | M | Before a retry; can veto or delay it. |

## Run phase — `run.mutate`

| Event | Kind | When it fires |
| ----- | ---- | ------------- |
| `run.pre_start` | M | Late, before execution begins; can tune timeout/retries/output, not planning state. |
| `run.post_start` | O | Just after execution starts. |
| `run.pre_shutdown` | O | Before the run shuts down. |
| `run.post_shutdown` | O | After shutdown — common lifecycle-observer target. |

## Review phase — `review.mutate`

The fetch/fix hooks are active under `productize reviews fix`; the watch hooks under the daemon-owned `productize reviews watch` parent run.

| Event | Kind | When it fires |
| ----- | ---- | ------------- |
| `review.pre_fetch` | M | Mutates review fetch configuration. |
| `review.post_fetch` | M | Rewrites fetched review issues. |
| `review.pre_batch` | M | Rewrites review issue batches. |
| `review.post_fix` | O | After one issue is fixed. |
| `review.pre_resolve` | M | Before remote resolution; can suppress it. |
| `review.watch_pre_round` | M | After provider-current status, before fetch; `continue:false` must set `stop_reason`. |
| `review.watch_post_round` | O | After child fix validation and optional push. |
| `review.watch_pre_push` | M | Immediately before `git push`; `push:false` stops the watch and must set `stop_reason`. |
| `review.watch_finished` | O | Terminal notification (clean, stopped, failed, cancelled, or max-round). |

## Artifact phase — `artifacts.write`

| Event | Kind | When it fires |
| ----- | ---- | ------------- |
| `artifact.pre_write` | M | Before a write; can rewrite the path or content, or cancel the write. |
| `artifact.post_write` | O | After a write completes. |

---

## Event and lifecycle callbacks

Not `execute_hook` events, but part of the author surface:

| Method | Registration | Purpose |
| ------ | ------------ | ------- |
| `on_event` | `onEvent(handler, ...kinds)` | Bus events after `initialize`, if `events.read` was accepted. |
| `health_check` | `onHealthCheck(handler)` | Answers host health probes. |
| `shutdown` | `onShutdown(handler)` | Graceful cleanup before process exit. |

## Rules worth remembering

- Mutable hooks chain by priority (lower first); observe-only hooks are concurrent and their return value is discarded.
- `{}` and `{"patch": {}}` are both no-op responses. Arrays in a patch **replace** wholesale — they are not merged.
- A `required: true` hook that fails aborts the run.
- `plan.pre_resolve_task_runtime` is the **only** seam for extension-driven runtime selection — don't try to change runtime in `plan.post_prepare_jobs` or `job.pre_execute`.
- `run.pre_start` is late in the pipeline; it can tune execution settings but cannot rewrite fields planning already consumed.
- Review-watch hooks cannot declare a PR clean or skip provider-current detection; immutable provider/head/status fields are rejected if a hook tries to mutate them.
