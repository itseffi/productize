package projectknowledge

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestMatchesBuiltinPruneIgnoresGitDirectoriesAndWorktreeFiles(t *testing.T) {
	t.Parallel()

	for _, isDir := range []bool{false, true} {
		if !matchesBuiltinPrune(".git", isDir) {
			t.Fatalf(".git prune with isDir=%t = false, want true", isDir)
		}
	}
	if matchesBuiltinPrune(".github", true) {
		t.Fatal(".github must remain scannable")
	}
}

func TestScanDetectsMixedLanguageMonorepo(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeFile(t, root, "pnpm-lock.yaml", "lockfileVersion: '9.0'\n")
	writeFile(t, root, "pnpm-workspace.yaml", "packages:\n  - apps/*\n")
	writeFile(t, root, "package.json", `{"workspaces":["apps/*"],"scripts":{"verify":"pnpm test"}}`)
	writeFile(t, root, "apps/web/package.json", `{
  "scripts":{"build":"vite build","test":"vitest","private":"ignored"},
  "dependencies":{"react":"19.0.0"},
  "devDependencies":{"vite":"7.0.0"}
}`)
	writeFile(t, root, "go.work", "go 1.24\n\nuse ./services/api\n")
	writeFile(t, root, "services/api/go.mod", "module example.com/api\n")
	writeFile(t, root, "services/worker/pyproject.toml", `
[project]
name = "worker"
dependencies = ["fastapi>=0.100", "pytest>=8", "ruff>=0.8"]

[tool.pytest.ini_options]
testpaths = ["tests"]

[tool.ruff]
line-length = 100
`)
	writeFile(t, root, "crates/core/Cargo.toml", `
[package]
name = "core"
version = "0.1.0"

[dependencies]
tokio = "1"
`)
	writeFile(t, root, "Makefile", "verify:\n\tgo test ./...\ntest:\n\tgo test ./...\n")
	writeFile(t, root, ".github/workflows/ci.yml", "name: CI\n")
	writeFile(t, root, ".gitlab-ci.yml", "test: {}\n")
	writeFile(t, root, ".circleci/config.yml", "version: 2.1\n")
	writeFile(t, root, "azure-pipelines.yaml", "steps: []\n")
	writeFile(t, root, ".buildkite/pipeline.yml", "steps: []\n")

	inv, err := Scan(context.Background(), Config{Root: root})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}

	wantUnits := map[string][]string{
		".|go":                   {"Go workspace"},
		".|node":                 {"Node workspace"},
		"apps/web|node":          {"React", "Vite"},
		"crates/core|rust":       {"Tokio"},
		"services/api|go":        nil,
		"services/worker|python": {"FastAPI", "pytest"},
	}
	if len(inv.Units) != len(wantUnits) {
		t.Fatalf("units = %#v, want %d units; diagnostics=%#v", inv.Units, len(wantUnits), inv.Diagnostics)
	}
	for _, unit := range inv.Units {
		key := unit.Path + "|" + unit.Ecosystem
		frameworks, ok := wantUnits[key]
		if !ok {
			t.Fatalf("unexpected unit %#v", unit)
		}
		for _, framework := range frameworks {
			if !slices.Contains(unit.Frameworks, framework) {
				t.Fatalf("unit %s frameworks = %#v, missing %q", key, unit.Frameworks, framework)
			}
		}
	}
	assertCommand(t, inv.Commands, "apps/web", "build", "pnpm build")
	assertCommand(t, inv.Commands, "services/api", "test", "go test ./...")
	assertCommand(t, inv.Commands, "services/worker", "test", "pytest")
	assertCommand(t, inv.Commands, "crates/core", "build", "cargo build")
	if inv.Summary.Checksum == "" {
		t.Fatal("inventory checksum is empty")
	}
	if got, want := inv.Summary.AutomationDetected, 5; got != want {
		t.Fatalf("AutomationDetected = %d, want %d: %#v", got, want, inv.Automation)
	}
}

func TestScanDetectsRequirementsOnlyPythonAndComposeServices(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeFile(t, root, "services/jobs/requirements.txt", "fastapi>=0.100\npytest>=8\n")
	writeFile(t, root, "deploy/compose.yaml", `services:
  api:
    build:
      context: ../services/api
  database:
    image: postgres:17
`)

	inv, err := Scan(context.Background(), Config{Root: root})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if !hasUnit(inv.Units, "services/jobs", "python") {
		t.Fatalf("requirements-only Python unit missing: %#v", inv.Units)
	}
	assertCommand(t, inv.Commands, "services/jobs", "test", "pytest")
	if !hasNamedUnit(inv.Units, "services/api", "container", "api") ||
		!hasNamedUnit(inv.Units, "deploy", "container", "database") {
		t.Fatalf("Compose service units missing: %#v", inv.Units)
	}
	assertCommand(t, inv.Commands, "deploy", "dev", "docker compose up api")
}

func TestScanImportsExplicitDocumentationAndRepositoryADRs(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeFile(t, root, "docs/architecture.md", `# System

Introductory prose must not be imported.

## Architecture

The API calls the worker.

### Internal Shape

This nested heading must be safely rebased.

## Compatibility

Go 1.24 or newer is required.
`)
	writeFile(t, root, "docs/adr/ADR-001.md", `# ADR-001: Keep a local control plane

## Status

Accepted

## Decision

Run the control plane locally.

## Constraints

- No external database.

## Supersedes

ADR-099
`)
	writeFile(t, root, "docs/decisions/ADR-002.md", `# ADR-002: Consider a remote service

## Status

Proposed

## Decision

Evaluate a remote service later.
`)

	inv, err := Scan(context.Background(), Config{Root: root})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if got, want := len(inv.Excerpts), 2; got != want {
		t.Fatalf("excerpts = %#v, want %d", inv.Excerpts, want)
	}
	if strings.Contains(inv.Excerpts[0].Content, "# Internal Shape") &&
		!strings.Contains(inv.Excerpts[0].Content, "###### Internal Shape") {
		t.Fatalf("nested heading was not safely rebased: %q", inv.Excerpts[0].Content)
	}
	if got, want := inv.Summary.RepositoryADRsDetected, 2; got != want {
		t.Fatalf("RepositoryADRsDetected = %d, want %d", got, want)
	}
	if got, want := inv.Summary.RepositoryADRsImported, 1; got != want {
		t.Fatalf("RepositoryADRsImported = %d, want %d", got, want)
	}
	if !hasDiagnostic(inv.Diagnostics, "repository_adr_reference_unresolved", "docs/adr/ADR-001.md") {
		t.Fatalf("expected unresolved ADR reference diagnostic: %#v", inv.Diagnostics)
	}
}

func TestScanLimitsRepositoryADRSectionsAndDiagnosesDuplicateIdentities(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	largeDecision := strings.Repeat("durable decision ", 20)
	writeFile(t, root, "docs/adrs/ADR-007.md", `# ADR-007: First record

## Status

Accepted

## Decision

`+largeDecision+`

## Superseded By

ADR-008
`)
	writeFile(t, root, "architecture/decisions/adr_007_duplicate.md", `# ADR 007: Duplicate record

## Status

Deprecated

## Decision

Keep the historical record.
`)

	inv, err := Scan(context.Background(), Config{
		Root:   root,
		Limits: Limits{MaxSectionBytes: 48},
	})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if got, want := inv.Summary.RepositoryADRsDetected, 2; got != want {
		t.Fatalf("RepositoryADRsDetected = %d, want %d", got, want)
	}
	if !hasDiagnostic(inv.Diagnostics, "repository_adr_section_truncated", "docs/adrs/ADR-007.md") {
		t.Fatalf("expected ADR section truncation diagnostic: %#v", inv.Diagnostics)
	}
	if !hasDiagnostic(inv.Diagnostics, "repository_adr_duplicate_identity", "docs/adrs/ADR-007.md") ||
		!hasDiagnostic(
			inv.Diagnostics,
			"repository_adr_duplicate_identity",
			"architecture/decisions/adr_007_duplicate.md",
		) {
		t.Fatalf("expected duplicate ADR diagnostics on both records: %#v", inv.Diagnostics)
	}
	if len(inv.Excerpts) != 0 {
		t.Fatalf("ADR sections were duplicated as documentation excerpts: %#v", inv.Excerpts)
	}
	if !strings.Contains(inv.RepositoryADRs[0].Decision, "[Truncated by Productize]") &&
		!strings.Contains(inv.RepositoryADRs[1].Decision, "[Truncated by Productize]") {
		t.Fatalf("oversized ADR decision was not safely truncated: %#v", inv.RepositoryADRs)
	}
	foundSupersededBy := false
	for _, adr := range inv.RepositoryADRs {
		if adr.SourcePath == "docs/adrs/ADR-007.md" && adr.SupersededBy == "ADR-008" {
			foundSupersededBy = true
		}
	}
	if !foundSupersededBy {
		t.Fatalf("explicit Superseded By section was not preserved: %#v", inv.RepositoryADRs)
	}
}

func TestTruncateMarkdownUTF8ClosesOpenFence(t *testing.T) {
	t.Parallel()

	content := "Durable example:\n\n```go\n" + strings.Repeat("fmt.Println(\"value\")\n", 20) + "```"
	truncated, changed := truncateMarkdownUTF8(content, 96)
	if !changed {
		t.Fatal("truncateMarkdownUTF8 changed = false, want true")
	}
	if len(truncated) > 96 {
		t.Fatalf("truncated markdown size = %d, want <= 96", len(truncated))
	}
	if got := strings.Count(truncated, "```"); got != 2 {
		t.Fatalf("markdown fence count = %d, want balanced fence\n%s", got, truncated)
	}
	if !strings.HasSuffix(truncated, "[Truncated by Productize]") {
		t.Fatalf("truncation marker missing\n%s", truncated)
	}
}

func TestScanProducesPartialDeterministicResultsForMalformedExcludedAndLimitedSources(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeFile(t, root, "apps/good/go.mod", "module example.com/good\n")
	writeFile(t, root, "apps/bad/package.json", "{")
	writeFile(t, root, "generated/ignored/package.json", `{"scripts":{"build":"bad"}}`)
	writeFile(t, root, "custom-output/ignored/package.json", `{"scripts":{"build":"also-bad"}}`)
	writeFile(t, root, "docs/security.md", "# Guide\n\n## Security\n\n"+strings.Repeat("safe ", 100))
	writeFile(t, root, "docs/notes.md", "# Notes\n\nArbitrary prose is not canonical project knowledge.\n")

	inv, err := Scan(context.Background(), Config{
		Root:     root,
		Excludes: []string{"custom-output/**"},
		Limits:   Limits{MaxSectionBytes: 32},
	})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if !hasUnit(inv.Units, "apps/good", "go") {
		t.Fatalf("valid sibling unit missing: %#v", inv.Units)
	}
	if slices.Contains(inv.Files, "generated/ignored/package.json") {
		t.Fatalf("generated output entered inventory: %#v", inv.Files)
	}
	if slices.Contains(inv.Files, "custom-output/ignored/package.json") {
		t.Fatalf("explicitly excluded file entered inventory: %#v", inv.Files)
	}
	if !hasDiagnostic(inv.Diagnostics, "manifest_malformed", "apps/bad/package.json") ||
		!hasDiagnostic(inv.Diagnostics, "documentation_section_truncated", "docs/security.md") {
		t.Fatalf("expected malformed and truncated diagnostics: %#v", inv.Diagnostics)
	}
	if !hasDiagnostic(inv.Diagnostics, "documentation_no_importable_sections", "docs/notes.md") {
		t.Fatalf("expected informational unclassified-document diagnostic: %#v", inv.Diagnostics)
	}
	if got, want := inv.Summary.UnresolvedFindings, 2; got != want {
		t.Fatalf("UnresolvedFindings = %d, want %d non-informational findings", got, want)
	}

	oversized, err := Scan(context.Background(), Config{Root: root, Limits: Limits{MaxSourceBytes: 64}})
	if err != nil {
		t.Fatalf("Scan(source limit): %v", err)
	}
	if got := countDiagnostics(oversized.Diagnostics, "source_too_large", "docs/security.md"); got != 1 {
		t.Fatalf(
			"oversized documentation diagnostics = %d, want one deduplicated finding: %#v",
			got,
			oversized.Diagnostics,
		)
	}

	limited, err := Scan(context.Background(), Config{Root: root, Limits: Limits{MaxEntries: 2}})
	if err != nil {
		t.Fatalf("Scan(limit): %v", err)
	}
	if !hasDiagnostic(limited.Diagnostics, "inventory_entry_limit_reached", "") {
		t.Fatalf("expected entry-limit diagnostic: %#v", limited.Diagnostics)
	}
}

func TestScanIsCreationOrderIndependentAndDoesNotFollowSymlinks(t *testing.T) {
	t.Parallel()

	first := t.TempDir()
	second := t.TempDir()
	files := []struct{ path, content string }{
		{"services/api/go.mod", "module example.com/api\n"},
		{"apps/web/package.json", `{"scripts":{"test":"vitest"},"dependencies":{"react":"19"}}`},
		{"docs/overview.md", "# Overview\n\n## Architecture\n\nPortable facts.\n"},
	}
	for _, file := range files {
		writeFile(t, first, file.path, file.content)
	}
	for index := len(files) - 1; index >= 0; index-- {
		writeFile(t, second, files[index].path, files[index].content)
	}
	external := t.TempDir()
	writeFile(t, external, "package.json", `{"scripts":{"build":"external"}}`)
	if err := os.Symlink(external, filepath.Join(first, "external-link")); err != nil {
		t.Fatalf("symlink external directory: %v", err)
	}
	if err := os.Symlink(external, filepath.Join(second, "external-link")); err != nil {
		t.Fatalf("symlink external directory in second repository: %v", err)
	}

	firstInventory, err := Scan(context.Background(), Config{Root: first})
	if err != nil {
		t.Fatalf("Scan(first): %v", err)
	}
	secondInventory, err := Scan(context.Background(), Config{Root: second})
	if err != nil {
		t.Fatalf("Scan(second): %v", err)
	}
	if slices.Contains(firstInventory.Files, "external-link/package.json") {
		t.Fatalf("external symlink was followed: %#v", firstInventory.Files)
	}
	if !reflect.DeepEqual(firstInventory, secondInventory) {
		t.Fatalf("inventories differ by creation order:\nfirst=%#v\nsecond=%#v", firstInventory, secondInventory)
	}
}

func assertCommand(t *testing.T, commands []Command, dir, kind, value string) {
	t.Helper()
	for _, command := range commands {
		if command.WorkingDirectory == dir && command.Kind == kind && command.Command == value {
			return
		}
	}
	t.Fatalf("command (%s, %s, %s) missing from %#v", dir, kind, value, commands)
}

func hasUnit(units []Unit, unitPath, ecosystem string) bool {
	for _, unit := range units {
		if unit.Path == unitPath && unit.Ecosystem == ecosystem {
			return true
		}
	}
	return false
}

func hasNamedUnit(units []Unit, unitPath, ecosystem, name string) bool {
	for _, unit := range units {
		if unit.Path == unitPath && unit.Ecosystem == ecosystem && unit.Name == name {
			return true
		}
	}
	return false
}

func hasDiagnostic(diagnostics []Diagnostic, code, diagnosticPath string) bool {
	for _, diagnostic := range diagnostics {
		if diagnostic.Code == code && (diagnosticPath == "" || diagnostic.Path == diagnosticPath) {
			return true
		}
	}
	return false
}

func countDiagnostics(diagnostics []Diagnostic, code, diagnosticPath string) int {
	count := 0
	for _, diagnostic := range diagnostics {
		if diagnostic.Code == code && diagnostic.Path == diagnosticPath {
			count++
		}
	}
	return count
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	filePath := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(filePath), err)
	}
	if err := os.WriteFile(filePath, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}
