# Host API reference

The Host API is the extension → Productize callback surface. It lets an extension read and write Productize state through the runtime instead of shelling out or touching internal files. In the TypeScript SDK you reach it through `context.host` inside a handler (or `extension.host`); in the Go SDK through the `HostAPI` on the hook context.

```ts
const extension = new Extension("demo", "0.1.0").onPromptPostBuild(async (context, payload) => {
  const tasks = await context.host.tasks.list({ workflow: "demo" });
  return { prompt_text: `${payload.prompt_text}\nOpen tasks: ${tasks.length}` };
});
```

## Global rules

- Calls are allowed only **after `initialize` succeeds** (otherwise `-32003 not_initialized`).
- Each method is gated by a capability. A call the accepted capabilities don't authorize returns `-32001 capability_denied`.
- All calls are **rejected during shutdown draining** with `shutdown_in_progress` (`-32004`).
- `host.artifacts.*` is scoped to the workspace root and `.productize/`; out-of-scope paths fail with `path_out_of_scope`.
- Every call is recorded in `~/.productize/runs/<run-id>/run.db`.

## Methods

| Method | Params | Returns | Capability |
| ------ | ------ | ------- | ---------- |
| `host.events.subscribe` | `{kinds}` | `{subscription_id}` | `events.read` |
| `host.events.publish` | `{kind, payload?}` | `{seq?}` | `events.publish` |
| `host.tasks.list` | `{workflow}` | `Task[]` | `tasks.read` |
| `host.tasks.get` | `{workflow, number}` | `Task` | `tasks.read` |
| `host.tasks.create` | `{workflow, title, body?, frontmatter?, update_index?}` | `Task` | `tasks.create` |
| `host.runs.start` | `{runtime}` | `{run_id, parent_run_id?}` | `runs.start` |
| `host.artifacts.read` | `{path}` | `{path, content}` | `artifacts.read` |
| `host.artifacts.write` | `{path, content}` | `{path, bytes_written}` | `artifacts.write` |
| `host.prompts.render` | `{template, params?}` | `{rendered}` | none |
| `host.memory.read` | `{workflow, task_file?}` | `{path, content, exists, needs_compaction}` | `memory.read` |
| `host.memory.write` | `{workflow, task_file?, content, mode?}` | `{path, bytes_written}` | `memory.write` |

## Notes by namespace

### `host.events`

The initial subscription is the unfiltered bus. `subscribe` narrows the filter and **replaces** any previous one. `publish` emits a custom event recorded as an `extension.event` on the bus.

### `host.tasks`

`create` is the correct way to add task files — it owns numbering and metadata refresh. Set `update_index: true` to append the new task to the workflow `_tasks.md` table. Do not write task files yourself via `host.artifacts.write`.

### `host.runs`

`start` returns once the child run is **accepted**, not when it finishes. The host appends the current run to the parent-run chain; calls are rejected with `recursion_depth_exceeded` once the chain reaches depth 3.

### `host.artifacts`

Paths must stay under the workspace root or `.productize/`. Reads and writes outside that scope fail with `path_out_of_scope`.

### `host.prompts`

`render` is a helper for the built-in prompt renderer. It is read-only and side-effect free, which is why it requires no capability.

### `host.memory`

Memory documents are Markdown files under `.productize/tasks/<workflow>/memory/`. Omitting `task_file` targets `MEMORY.md`. `mode: "append"` appends with a newline separator; the default replaces.

## Review providers

An extension with `providers.register` can register an executable review provider that Productize calls during `reviews fetch` and `reviews fix`. The host dispatches `fetch_reviews` and `resolve_issues` to the subprocess.

```toml
[security]
capabilities = ["providers.register"]

[[providers.review]]
name = "my-reviews"
kind = "extension"
```

**Go:**

```go
ext := extension.New("my-provider", "0.1.0").
    RegisterReviewProvider("my-reviews", extension.ReviewProvider{
        FetchReviewsFunc: func(ctx context.Context, rctx extension.ReviewProviderContext, req extension.FetchRequest) ([]extension.ReviewItem, error) {
            return items, nil
        },
        ResolveIssuesFunc: func(ctx context.Context, rctx extension.ReviewProviderContext, req extension.ResolveIssuesRequest) error {
            return nil
        },
    })
```

**TypeScript:**

```ts
const extension = new Extension("my-provider", "0.1.0").registerReviewProvider("my-reviews", {
  fetchReviews: async (ctx, req) => { /* return ReviewItem[] */ },
  resolveIssues: async (ctx, req) => { /* mark resolved */ },
});
```

| JSON-RPC method | Request | Response | When |
| --------------- | ------- | -------- | ---- |
| `fetch_reviews` | `{provider, pr, include_nitpicks?}` | `ReviewItem[]` | Once per provider per fetch cycle |
| `resolve_issues` | `{provider, pr, issues}` | `null` | After a successful fix round |

If an extension session already exists for the workspace the host reuses it; otherwise it starts a standalone single-extension manager for the duration of the review workflow and closes it afterward.

## Error codes

| Code | Meaning |
| ---- | ------- |
| `-32001` | `capability_denied` |
| `-32003` | `not_initialized` |
| `-32004` | `shutdown_in_progress` |
| `-32601` | `method_not_found` |
| `-32603` | `internal_error` |
