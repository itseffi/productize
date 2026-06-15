# Architecture

The execution model is deliberately small: an executable extension is a subprocess that speaks JSON-RPC 2.0 over stdin/stdout. Declarative extensions have no process at all — they only contribute manifest-declared assets.

## Subprocess + wire protocol

- **Transport**: line-delimited UTF-8 JSON over the extension's stdin/stdout. One JSON object per line, each a JSON-RPC 2.0 message. There are no batch requests.
- **Framing**: stdout carries protocol messages; the extension is free to use stderr for its own logs.
- **Correlation**: responses are matched to requests by JSON-RPC `id`. Responses may arrive out of order.
- **Process model**: every Productize run spawns a **fresh subprocess**. There is no restart or session resume in v1 — when the run ends, the process is shut down.

The subprocess command comes from the manifest:

```toml
[subprocess]
command = "node"               # required if the extension declares hooks
args = ["dist/index.js"]
env = { LOG_LEVEL = "info" }
shutdown_timeout = "5s"
health_check_period = "30s"
```

## The initialize handshake

`initialize` is the first request the host sends. The extension replies declaring:

- the protocol version it speaks (`1`),
- `accepted_capabilities` — a subset of the capabilities the host granted,
- the hooks it serves,
- `supports` flags such as `supports.on_event` (to receive bus events) and `supports.health_check`.

The host sends the operator-confirmed capability list as `granted_capabilities`. If the extension accepts a capability it was not granted, the host rejects the session. No hook is dispatched and no Host API call is allowed until `initialize` succeeds.

## Two traffic directions

| Direction | Methods |
| --------- | ------- |
| host → extension | `initialize`, `execute_hook`, `on_event`, `health_check`, `shutdown` (plus `fetch_reviews` / `resolve_issues` for review providers) |
| extension → host | `host.events.*`, `host.tasks.*`, `host.runs.*`, `host.artifacts.*`, `host.prompts.render`, `host.memory.*` |

The extension-to-host direction is the [Host API](./host-api-reference.md): it exists so an extension never has to shell out to `productize` or write internal files by hand.

## Capability-based security

Capabilities are declared in the manifest, confirmed by the operator at install, and enforced by the runtime in two places:

- when the extension registers or serves a hook, and
- when the extension calls a Host API method.

A denied call returns JSON-RPC error `-32001 capability_denied`. Two capabilities — `network.egress` and `subprocess.spawn` — are **advisory only**: they document intent and aid auditing, but the operating system does not sandbox them. See the [capability reference](./capability-reference.md).

## Hook dispatch

Hooks come in two kinds, and the dispatch semantics differ:

- **Mutable** hooks form a **chain ordered by priority**. Each handler receives the current payload and may return a patch; the patched value becomes the input to the next handler. Lower-numbered priorities run first (0–1000, default 500). The final value flows back into the run.
- **Observe-only** hooks are dispatched **concurrently**, best-effort. Any value they return is ignored. They are taps for logging, notification, and audit.

A hook may be marked `required: true` in the manifest. If a required hook fails, the run aborts. Each dispatch has a timeout (default ~5s). The capability that gates a hook is checked **before** dispatch. See the [hook reference](./hook-reference.md).

## Events

An extension that accepts `events.read` and reports `supports.on_event = true` receives bus events through `on_event`. The subscription starts unfiltered; the extension can narrow it with `host.events.subscribe({ kinds })`. The event envelope and kinds are documented in [Events](../events.md).

## Discovery and precedence

Productize discovers extensions from three scopes, in this order:

1. **bundled** — embedded in the binary
2. **user** — `~/.productize/extensions/<name>/`
3. **workspace** — `<root>/.productize/extensions/<name>/`

When names collide, effective **precedence is the reverse**: `workspace > user > bundled`. Discovery is separate from enablement — bundled extensions are enabled by default; user and workspace extensions are discovered but **disabled** until the operator enables them on that machine. See [Trust & enablement](./trust-and-enablement.md).

## Observability

Every hook dispatch and Host API call is recorded for daemon-managed runs in:

```
~/.productize/runs/<run-id>/run.db
```

The bus also emits extension lifecycle events such as `extension.loaded`, `extension.ready`, and `extension.failed`.
