# Migration guide

> **Scope.** v1 is the first supported extension authoring surface: `extension.toml` manifests, JSON-RPC 2.0 over stdin/stdout, the official Go and TypeScript SDKs, and local enablement via `productize ext enable`. There is no earlier released format to migrate *from* — this page exists only for anyone who hand-rolled an extension against the raw protocol before the SDKs were published. If that isn't you, you can skip it and start from [Getting started](./getting-started.md).

## If you wrote a pre-SDK prototype

The shortest path is to keep your business logic and move everything around it onto the supported surface:

1. **Manifest.** Put subprocess metadata in `extension.toml` (`command`, `args`, `env`) and declare capabilities under `[security]`.
2. **Entrypoint.** Replace any hand-written stdio loop with the SDK: `new Extension(...).start()` (TypeScript) or `extension.New(...).Start(ctx)` (Go). Let the SDK negotiate `initialize` — protocol version, capability grants, and `supports` flags.
3. **Side effects.** Replace direct filesystem writes for tasks, artifacts, and memory with [Host API](./host-api-reference.md) calls (`host.tasks.create`, `host.artifacts.write`, `host.memory.write`).
4. **Recursion.** Replace any recursive `productize` shellout with `host.runs.start`, so parent-run propagation and recursion-depth protection stay correct.
5. **Trust.** Stop relying on implicit activation by repository presence. Install and enable explicitly with `productize ext install` and `productize ext enable`.
6. **Tests.** Add `initialize`, hook, and shutdown coverage with the SDK [test harness](./testing.md).

## Pattern map

| Prototype pattern | Supported v1 pattern |
| ----------------- | -------------------- |
| Hand-written stdio loop | `Extension(...).start()` / `extension.New(...).Start(ctx)` |
| Custom `initialize` parsing | Let the SDK negotiate version, capabilities, and `supports` flags |
| Writing `.productize/tasks/...` directly | `host.tasks.create` / `host.memory.write` |
| Shelling out to `productize exec` | `host.runs.start` |
| Implicit trust by repo presence | `productize ext install` + `productize ext enable` |

## Declarative prototypes

If you prototyped a provider or skill pack: move provider entries under `[[providers.ide]]`, `[[providers.review]]`, or `[[providers.model]]`; move skill packs under `[resources] skills = ["skills/*"]`; and declare `providers.register` or `skills.ship` explicitly. Then start from `@productize/create-extension` and keep tests on the official harness.

Protocol version `1` is the supported wire contract for this release line. If your prototype used different method names or assumed a different `initialize` direction, update it to match the published protocol before sharing it.
