# Hello world (Go)

A minimal Go extension that logs the final status of every run. It uses the Go SDK at `github.com/itseffi/productize/sdk/extension`. For a fuller, real-world example, read [`extensions/qa-workflow/`](../../extensions/qa-workflow/) — a Go subprocess extension that ships in the repo.

## 1. Create the project

```bash
mkdir hello-go && cd hello-go
go mod init example.com/hello-go
go get github.com/itseffi/productize/sdk/extension@v0.1.10
go mod tidy
```

## 2. `main.go`

```go
package main

import (
	"context"
	"fmt"
	"os"

	extension "github.com/itseffi/productize/sdk/extension"
)

func main() {
	ext := extension.New("hello-go", "0.1.0").
		OnRunPostShutdown(func(
			_ context.Context,
			_ extension.HookContext,
			payload extension.RunPostShutdownPayload,
		) error {
			fmt.Fprintf(os.Stderr, "run %s finished with %s\n", payload.RunID, payload.Summary.Status)
			return nil
		})

	if err := ext.Start(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
```

`ext.Start` takes over stdin/stdout, runs the `initialize` handshake, and dispatches hooks until the host sends `shutdown`. Write your own logs to **stderr** — stdout carries the JSON-RPC protocol.

## 3. `extension.toml`

```toml
[extension]
name = "hello-go"
version = "0.1.0"
description = "Hello-world Go extension"
min_productize_version = "0.1.10"

[subprocess]
command = "go"
args = ["run", "."]

[security]
capabilities = ["run.mutate"]

[[hooks]]
event = "run.post_shutdown"
```

`run.post_shutdown` is an observe-only hook, so the handler's return value is ignored — it's purely a tap. It belongs to the `run.mutate` capability family. For production, compile a binary (`go build -o hello-go .`) and point `command` at it rather than using `go run`.

## 4. Install and enable

```bash
productize ext install --yes .
productize ext enable hello-go
productize ext doctor          # confirm the manifest is healthy
```

## 5. See it fire

```bash
productize exec --extensions "hello from the Go extension"
```

When the run shuts down you'll see the final status on stderr.

## Faster path

The scaffolder can generate this starting point for you:

```bash
npx @productize/create-extension hello-go --template lifecycle-observer --runtime go --module example.com/hello-go
```

## Next

- [Hook reference](./hook-reference.md) — the other 31 hooks
- [Host API reference](./host-api-reference.md) — calling back into Productize
- [Testing](./testing.md) — the Go test harness
