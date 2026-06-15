package agents

import "embed"

// FS holds the bundled reusable-agent fixtures installed by `productize setup`.
//
//go:embed README.md productize-operator/AGENT.md
var FS embed.FS
