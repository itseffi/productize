# Testing extensions

Test at two levels:

1. **Fast in-process tests** against the SDK test harness — drive `initialize`, hook dispatch, events, health checks, and shutdown without spawning a process.
2. **At least one real subprocess smoke test** against the Productize runtime, so you exercise actual stdin/stdout framing and manifest-driven startup.

## TypeScript: `@productize/extension-sdk/testing`

The testing entrypoint exports:

- `TestHarness` — host-driven `initialize`, hook dispatch, event delivery, health checks, and shutdown.
- `MockTransport` — lower-level transport for testing ID correlation, out-of-order responses, JSON-RPC error propagation, and EOF/shutdown behavior.

```ts
import test from "node:test";
import assert from "node:assert/strict";

import { CAPABILITIES, HOOKS } from "@productize/extension-sdk";
import { TestHarness } from "@productize/extension-sdk/testing";

import { createPromptDecoratorExtension } from "../src/extension.js";

test("decorates prompt text", async () => {
  const harness = new TestHarness({
    granted_capabilities: [CAPABILITIES.promptMutate],
  });
  const extension = createPromptDecoratorExtension();

  const run = harness.run(extension);
  await harness.initialize({ name: "demo", version: "0.1.0", source: "workspace" });

  const response = await harness.dispatchHook(
    "hook-1",
    {
      name: HOOKS.promptPostBuild,
      event: HOOKS.promptPostBuild,
      mutable: true,
      required: false,
      priority: 500,
      timeout_ms: 5000,
    },
    {
      run_id: "run-1",
      job_id: "job-1",
      prompt_text: "hello",
      batch_params: { name: "demo" },
    }
  );

  assert.deepEqual(response, { patch: { prompt_text: "hello\n\nDecorated by demo." } });

  await harness.shutdown({ reason: "run_completed", deadline_ms: 1000 });
  await run;
});
```

## Go: `sdk/extension/testing`

The Go SDK provides the equivalent harness and mock transport under `sdk/extension/testing` (`TestHarness`, `MockTransport`). Construct the harness with the granted capabilities, run the extension, drive `initialize` and `DispatchHook`, assert the returned patch, then `Shutdown`. Combine it with a standard `go test` for a real subprocess smoke test that builds and launches the manifest entrypoint.

## When to add a real subprocess smoke test

Add one whenever the extension:

- depends on real stdin/stdout framing,
- reads environment variables at runtime,
- relies on manifest-driven command execution, or
- you want coverage for startup and shutdown against the real manager.

The `lifecycle-observer` starter template carries this kind of smoke coverage on the Go side as a reference.

## Suggested test matrix

- `initialize` succeeds with the expected accepted capabilities.
- `initialize` fails on an unsupported protocol version.
- Each mutable hook returns the patch shape you expect.
- Event subscriptions narrow correctly.
- Shutdown exits cleanly.
- Any Host API call you depend on round-trips through the harness.

## Common mistakes

- Asserting only the patch shape and never running the subprocess.
- Writing artifacts or memory files directly instead of exercising the Host API.
- Assuming observe-only hook delivery is strictly ordered — it is concurrent and best-effort.
