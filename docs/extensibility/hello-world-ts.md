# Hello world (TypeScript)

A minimal TypeScript extension that logs the final status of every run, using `@productize/extension-sdk` (source at `sdk/extension-sdk-ts/`).

## 1. Create the project

```bash
mkdir hello-ts && cd hello-ts
npm init -y
npm install @productize/extension-sdk
npm install --save-dev typescript @types/node
```

## 2. `tsconfig.json`

```json
{
  "compilerOptions": {
    "target": "ES2022",
    "module": "NodeNext",
    "moduleResolution": "NodeNext",
    "strict": true,
    "rootDir": ".",
    "outDir": "dist",
    "types": ["node"]
  },
  "include": ["src/**/*.ts"]
}
```

## 3. `src/index.ts`

```ts
import { Extension } from "@productize/extension-sdk";

const extension = new Extension("hello-ts", "0.1.0").onRunPostShutdown(
  async (_context, payload) => {
    process.stderr.write(`run ${payload.run_id} finished with ${payload.summary.status}\n`);
  }
);

extension.start().catch(error => {
  process.stderr.write(`${error instanceof Error ? error.message : String(error)}\n`);
  process.exitCode = 1;
});
```

`extension.start()` runs the `initialize` handshake and dispatches hooks over stdin/stdout. Keep your own output on **stderr** — stdout is the JSON-RPC channel.

## 4. `extension.toml`

```toml
[extension]
name = "hello-ts"
version = "0.1.0"
description = "Hello-world TypeScript extension"
min_productize_version = "0.1.10"

[subprocess]
command = "node"
args = ["dist/src/index.js"]

[security]
capabilities = ["run.mutate"]

[[hooks]]
event = "run.post_shutdown"
```

`run.post_shutdown` is observe-only (its return value is ignored) and lives in the `run.mutate` capability family. The `args` path must match your `outDir` — with the `tsconfig` above, `src/index.ts` compiles to `dist/src/index.js`.

## 5. Build, install, enable

```bash
npx tsc -p tsconfig.json
productize ext install --yes .
productize ext enable hello-ts
productize ext doctor
```

## 6. See it fire

```bash
productize exec --extensions "hello from the TypeScript extension"
```

The final run status appears on stderr at shutdown.

## Faster path

Start from the scaffolded template instead of writing the files by hand:

```bash
npx @productize/create-extension hello-ts --template lifecycle-observer
```

## Next

- [Hook reference](./hook-reference.md)
- [Host API reference](./host-api-reference.md)
- [Testing](./testing.md)
