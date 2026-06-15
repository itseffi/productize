# Extensions

Extensions let you change what Productize does at runtime — decorate prompts, add planning steps, intercept artifact writes, ship skills and reusable agents, or plug in your own review provider — without rebuilding the binary.

## What an extension is

An extension is a directory with a manifest (`extension.toml`) and, optionally, a program. There are two flavours, and one extension can be both:

- **Executable** — a subprocess Productize spawns during a run. It speaks JSON-RPC over stdin/stdout, registers [hooks](./hook-reference.md) on lifecycle events, and can call back into Productize through the [Host API](./host-api-reference.md). Example: [`extensions/qa-workflow/`](../../extensions/qa-workflow/).
- **Declarative** — no subprocess. The manifest just ships [skills](../skills.md) and/or [reusable agents](../reusable-agents.md) into the catalog. Example: [`extensions/idea-forge/`](../../extensions/idea-forge/).

## When to build one

| You want to… | Build an extension |
| ------------ | ------------------ |
| Add a prompt prefix, system addendum, or context to every run | Executable, `prompt.mutate` |
| React to run/job/session lifecycle (log, notify, audit) | Executable, observe-only hooks |
| Add or filter planning steps and task batches | Executable, `plan.mutate` |
| Intercept, rewrite, or block artifact writes | Executable, `artifacts.write` |
| Integrate a custom code-review source | Executable, `providers.register` + `review.mutate` |
| Distribute a pack of skills or agents | Declarative, `skills.ship` / `agents.ship` |

If you only want to write a single skill for your own project, you don't need an extension — see [Skills & the catalog](../skills.md). Extensions are for **executable behavior** and for **distributing** assets to other people.

## Mental model

Productize is the host. On every run it discovers extensions, spawns the enabled executable ones as fresh subprocesses, and negotiates an `initialize` handshake. From then on:

- The host **dispatches hooks** to the extension at fixed points in the run.
- The extension may **call back** into the host through the Host API (read tasks, write memory, publish events, start child runs).
- Security is **capability-based**: the manifest declares what the extension may do, the operator confirms it at install, and the runtime enforces it on every hook and Host API call.

There is no marketplace and no trust tiers. Trust comes from reviewing the capabilities an extension requests and deciding, on your own machine, whether to enable it.

## Documentation

| Page | Covers |
| ---- | ------ |
| [Getting started](./getting-started.md) | Scaffold, build, install, enable, verify |
| [Architecture](./architecture.md) | Subprocess + JSON-RPC model, handshake, dispatch, discovery |
| [Capability reference](./capability-reference.md) | All 20 capabilities and what each unlocks |
| [Hook reference](./hook-reference.md) | All 32 hook events, phases, and mutate semantics |
| [Host API reference](./host-api-reference.md) | Methods the extension can call back into |
| [Hello world (Go)](./hello-world-go.md) | Minimal Go extension end to end |
| [Hello world (TypeScript)](./hello-world-ts.md) | Minimal TypeScript extension end to end |
| [Testing](./testing.md) | SDK test harnesses and what to assert |
| [Trust & enablement](./trust-and-enablement.md) | Discovery scopes, precedence, consent model |
| [Migration guide](./migration-guide.md) | Moving pre-SDK prototypes onto v1 |

## Quick start

```bash
npx @productize/create-extension my-ext --template lifecycle-observer
cd my-ext
npm run build
productize ext install --yes .
productize ext enable my-ext
productize ext doctor
```

See [Getting started](./getting-started.md) for the full walkthrough.
