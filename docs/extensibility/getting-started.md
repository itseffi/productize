# Getting started

The fastest path from nothing to a working, enabled extension.

## Prerequisites

- **Node 18+** for TypeScript or JavaScript extensions
- **Go 1.24+** for Go extensions
- A Productize build that includes the v1 extension runtime

## Scaffold

`@productize/create-extension` generates a project from one of four starter templates: `lifecycle-observer`, `prompt-decorator`, `review-provider`, and `skill-pack`.

```bash
npx @productize/create-extension my-ext --template lifecycle-observer
cd my-ext
npm run build
```

The scaffolder runs `npm install` by default; pass `--skip-install` to manage dependencies yourself. For a Go executable extension, add `--runtime go --module example.com/my-ext`.

## Project layout

A scaffolded TypeScript extension looks like:

```
my-ext/
├── extension.toml        # manifest: identity, subprocess, capabilities, hooks
├── package.json
├── tsconfig.json
├── src/
│   ├── extension.ts      # hook handlers (testable in isolation)
│   └── index.ts          # entrypoint: builds the Extension and calls start()
└── test/                 # SDK test-harness tests
```

The manifest is the contract. A minimal executable manifest:

```toml
[extension]
name = "my-ext"
version = "0.1.0"
description = "What this extension does"
min_productize_version = "0.1.10"

[subprocess]
command = "node"
args = ["dist/index.js"]

[security]
capabilities = ["run.mutate"]

[[hooks]]
event = "run.post_shutdown"
```

See the [capability reference](./capability-reference.md) and [hook reference](./hook-reference.md) for the full set of values.

## Install and enable

```bash
productize ext install --yes .      # copy into ~/.productize/extensions/<name>/
productize ext enable my-ext        # turn it on, this machine only
```

`ext install` prints the capabilities the manifest requests before it installs — that printout is your review point. User- and workspace-scoped extensions install **disabled**; `ext enable` flips local operator state. Bundled extensions are enabled by default.

`ext install` also accepts:

| Flag | Meaning |
| ---- | ------- |
| `--yes`, `-y` | Skip the confirmation prompt |
| `--remote local\|github` | Install from a local path or a GitHub repo archive |
| `--ref <git-ref>` | Branch, tag, or commit (with `--remote github`) |
| `--subdir <path>` | Extension subdirectory inside the repo |

## Verify

```bash
productize ext list           # all discovered extensions across scopes
productize ext inspect my-ext # winning manifest, capabilities, enablement
productize ext doctor         # validate manifests, report health warnings
```

## See it fire

The `lifecycle-observer` template handles `run.post_shutdown`, so any run path exercises it:

```bash
productize exec --extensions "summarize the repository state"
```

Executable extensions run when extensions are enabled for the run. For `productize exec`, pass `--extensions`; daemon-backed workflow and review runs load enabled extensions automatically.

## Next

- [Hello world (Go)](./hello-world-go.md) / [Hello world (TypeScript)](./hello-world-ts.md)
- [Architecture](./architecture.md)
- [Testing](./testing.md)
