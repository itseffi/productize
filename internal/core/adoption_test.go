package core

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/itseffi/productize/internal/core/model"
)

func TestAdoptExistingProjectCreatesProjectKnowledgeFromRepoFacts(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestFile(t, root, "go.mod", "module example.com/app\n")
	writeTestFile(t, root, "package.json", `{"scripts":{"build":"vite build","test":"vitest","lint":"eslint ."}}`)
	writeTestFile(t, root, "pnpm-lock.yaml", "lockfileVersion: '9.0'\n")
	writeTestFile(t, root, "Makefile", "verify:\n\tgo test ./...\ntest:\n\tgo test ./...\n")
	writeTestFile(t, root, "README.md", "# Demo\n")
	writeTestFile(t, root, "docs/overview.md", "# Overview\n")
	writeTestFile(t, root, "AGENTS.md", "# Instructions\n")
	writeTestFile(t, root, ".cursor/rules/style.md", "# Cursor rules\n")
	writeTestFile(t, root, "node_modules/pkg/ignored.md", "ignored\n")
	writeTestFile(t, root, ".productize/runs/run-1/ignored.md", "ignored\n")
	writeTestFile(t, root, ".productize/tasks/feature/adrs/adr-001.md", acceptedADR("Use project context"))
	writeTestFile(t, root, ".productize/tasks/feature/memory/MEMORY.md", `# Workflow Memory

## Current State

Ignore this current state.

## Shared Decisions

- Use durable context before planning.

## Shared Learnings

- Existing Makefile owns verification.

## Open Risks

- Context can go stale.

## Handoffs

- Refresh before a major workflow.
`)
	writeTestFile(t, root, ".productize/tasks/feature/memory/task_01.md", "task-local detail must not promote\n")
	writeTestFile(
		t,
		root,
		".productize/tasks/_archived/1700000000-old/adrs/adr-002.md",
		acceptedADR("Keep archived decisions visible"),
	)

	result, err := adoptExistingProject(context.Background(), model.ProjectAdoptionConfig{WorkspaceRoot: root})
	if err != nil {
		t.Fatalf("adoptExistingProject: %v", err)
	}
	if got, want := len(result.Created), 5; got != want {
		t.Fatalf("created count = %d, want %d: %#v", got, want, result.Created)
	}
	if result.PromotedADRs != 2 {
		t.Fatalf("PromotedADRs = %d, want 2", result.PromotedADRs)
	}
	if result.PromotedMemoryItems != 4 {
		t.Fatalf("PromotedMemoryItems = %d, want 4", result.PromotedMemoryItems)
	}

	if _, err := os.Stat(filepath.Join(root, ".productize", "project", "inventory.md")); !os.IsNotExist(err) {
		t.Fatalf("expected no inventory doc to be generated, stat err = %v", err)
	}

	decisions := readTestFile(t, root, ".productize/project/decisions.md")
	for _, snippet := range []string{
		"feature/adrs/adr-001.md",
		"Use project context",
		"_archived/1700000000-old/adrs/adr-002.md",
		"Keep archived decisions visible",
		"Use durable context before planning.",
	} {
		if !strings.Contains(decisions, snippet) {
			t.Fatalf("expected decisions to include %q\n%s", snippet, decisions)
		}
	}
	if strings.Contains(decisions, "task-local detail") || strings.Contains(decisions, "Ignore this current state") {
		t.Fatalf("expected decisions to omit task-local or non-durable memory\n%s", decisions)
	}
	contextDoc := readTestFile(t, root, ".productize/project/context.md")
	for _, snippet := range []string{
		"Existing Makefile owns verification.",
		"Refresh before a major workflow.",
	} {
		if !strings.Contains(contextDoc, snippet) {
			t.Fatalf("expected context to include %q\n%s", snippet, contextDoc)
		}
	}
	if strings.Contains(contextDoc, root) {
		t.Fatalf("expected portable context without absolute root\n%s", contextDoc)
	}
	constraints := readTestFile(t, root, ".productize/project/constraints.md")
	if !strings.Contains(constraints, "Context can go stale.") {
		t.Fatalf("expected constraints to include open workflow risks\n%s", constraints)
	}
}

func TestAdoptExistingProjectParsesAndRoutesStructuredADRs(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestFile(t, root, ".productize/tasks/brain/adrs/adr-007.md", `---
kind: architecture
status: accepted
date: 2026-08-05
supersedes:
  - ADR-002
---

# ADR-007: Centralize project knowledge

## Status

Proposed

## Date

2020-01-01

## Decision

Generate one canonical project knowledge read model.

## Constraints

- Generated knowledge must remain portable.

## Consequences

### Positive

- Future workflows inherit durable decisions.

### Risks

- A failed refresh can leave derived knowledge stale.
`)
	writeTestFile(t, root, ".productize/tasks/brain/adrs/adr-008.md", `# ADR-008: Retain historical decisions

## Status

Deprecated

## Date

2026-08-04

## Decision

Retain deprecated decisions for historical context.

## Consequences

Readers can distinguish current from historical guidance.
`)
	writeTestFile(t, root, ".productize/tasks/brain/adrs/adr-009.md", `# ADR-009: Old project context format

## Status

Superseded by ADR-007

## Decision

Use the original project context format.
`)
	writeTestFile(t, root, ".productize/tasks/brain/adrs/adr-010.md", `---
kind: technical
status: proposed
date: 2026-08-05
supersedes: []
---

# ADR-010: Proposed implementation

## Decision

This proposal must not enter canonical knowledge.
`)

	result, err := adoptExistingProject(context.Background(), model.ProjectAdoptionConfig{WorkspaceRoot: root})
	if err != nil {
		t.Fatalf("adoptExistingProject: %v", err)
	}
	if result.PromotedADRs != 3 {
		t.Fatalf("PromotedADRs = %d, want 3", result.PromotedADRs)
	}

	decisions := readTestFile(t, root, ".productize/project/decisions.md")
	for _, snippet := range []string{
		"brain/ADR-007",
		"Status: `accepted`",
		"Date: `2026-08-05`",
		"Supersedes: `ADR-002`",
		"Generate one canonical project knowledge read model.",
		"Future workflows inherit durable decisions.",
		"Retain deprecated decisions for historical context.",
		"Status: `deprecated`",
		"Status: `superseded`",
		"Superseded by: `ADR-007`",
	} {
		if !strings.Contains(decisions, snippet) {
			t.Fatalf("expected decisions to include %q\n%s", snippet, decisions)
		}
	}
	if strings.Contains(decisions, "This proposal must not enter canonical knowledge.") {
		t.Fatalf("expected proposed ADR to be excluded\n%s", decisions)
	}

	architecture := readTestFile(t, root, ".productize/project/architecture.md")
	if !strings.Contains(architecture, "Centralize project knowledge") ||
		!strings.Contains(architecture, "Generate one canonical project knowledge read model.") {
		t.Fatalf("expected architecture-classified ADR to be promoted\n%s", architecture)
	}
	if strings.Contains(architecture, "Retain historical decisions") {
		t.Fatalf("expected non-architecture ADR to stay out of architecture doc\n%s", architecture)
	}

	constraints := readTestFile(t, root, ".productize/project/constraints.md")
	for _, snippet := range []string{
		"Generated knowledge must remain portable.",
		"A failed refresh can leave derived knowledge stale.",
	} {
		if !strings.Contains(constraints, snippet) {
			t.Fatalf("expected constraints to include %q\n%s", snippet, constraints)
		}
	}
}

func TestWorkflowKnowledgeHasStableIdentityAndSemanticsAfterMove(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	activeDir := filepath.Join(root, ".productize", "tasks", "brain")
	writeTestFile(t, activeDir, "adrs/adr-001.md", acceptedADR("Survive archive transition"))
	writeTestFile(t, activeDir, "memory/MEMORY.md", `# Workflow Memory

## Shared Decisions

- Shared memory survives the directory move.

## Handoffs

- Active-only operational handoff.
`)

	before, err := scanExistingProject(context.Background(), root)
	if err != nil {
		t.Fatalf("scanExistingProject(active): %v", err)
	}
	if got := before.AcceptedADRs[0].Identity; got != "brain/ADR-001" {
		t.Fatalf("active ADR identity = %q", got)
	}

	archivedDir := filepath.Join(root, ".productize", "tasks", "_archived", "1777917856910-a13a5046-brain")
	if err := os.MkdirAll(filepath.Dir(archivedDir), 0o755); err != nil {
		t.Fatalf("mkdir archive root: %v", err)
	}
	if err := os.Rename(activeDir, archivedDir); err != nil {
		t.Fatalf("move workflow into archive: %v", err)
	}

	after, err := scanExistingProject(context.Background(), root)
	if err != nil {
		t.Fatalf("scanExistingProject(archived): %v", err)
	}
	if got := after.AcceptedADRs[0].Identity; got != "brain/ADR-001" {
		t.Fatalf("archived ADR identity = %q, want stable identity", got)
	}
	activeADR := before.AcceptedADRs[0]
	archivedADR := after.AcceptedADRs[0]
	activeADR.SourcePath = ""
	archivedADR.SourcePath = ""
	if !reflect.DeepEqual(activeADR, archivedADR) {
		t.Fatalf("ADR semantics changed after archive:\nactive=%#v\narchived=%#v", activeADR, archivedADR)
	}
	if len(after.WorkflowMemories) != 1 || !after.WorkflowMemories[0].Archived {
		t.Fatalf("expected archived workflow memory, got %#v", after.WorkflowMemories)
	}
	activeMemory := before.WorkflowMemories[0]
	archivedMemory := after.WorkflowMemories[0]
	activeMemory.Path = ""
	archivedMemory.Path = ""
	activeMemory.Archived = false
	archivedMemory.Archived = false
	if !reflect.DeepEqual(activeMemory, archivedMemory) {
		t.Fatalf(
			"workflow memory semantics changed after archive:\nactive=%#v\narchived=%#v",
			activeMemory,
			archivedMemory,
		)
	}

	if _, err := adoptExistingProject(
		context.Background(),
		model.ProjectAdoptionConfig{WorkspaceRoot: root},
	); err != nil {
		t.Fatalf("adoptExistingProject: %v", err)
	}
	decisions := readTestFile(t, root, ".productize/project/decisions.md")
	if !strings.Contains(decisions, "Shared memory survives the directory move.") {
		t.Fatalf("expected archived shared memory in decisions\n%s", decisions)
	}
	contextDoc := readTestFile(t, root, ".productize/project/context.md")
	if strings.Contains(contextDoc, "Active-only operational handoff.") {
		t.Fatalf("expected archived handoff to be excluded\n%s", contextDoc)
	}
}

func TestAdoptExistingProjectHonorsDryRunAndOverwriteSafety(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestFile(t, root, "go.mod", "module example.com/app\n")

	dryRun, err := adoptExistingProject(context.Background(), model.ProjectAdoptionConfig{
		WorkspaceRoot: root,
		DryRun:        true,
	})
	if err != nil {
		t.Fatalf("adoptExistingProject(dry-run): %v", err)
	}
	if len(dryRun.Created) != 5 {
		t.Fatalf("dry-run Created count = %d, want 5", len(dryRun.Created))
	}
	if _, err := os.Stat(model.ProjectBaseDirForWorkspace(root)); !os.IsNotExist(err) {
		t.Fatalf("expected dry-run to avoid creating project dir, stat err=%v", err)
	}

	writeTestFile(t, root, ".productize/project/context.md", "# Human Context\n")
	result, err := adoptExistingProject(context.Background(), model.ProjectAdoptionConfig{WorkspaceRoot: root})
	if err != nil {
		t.Fatalf("adoptExistingProject(unmarked): %v", err)
	}
	if !containsString(result.Skipped, ".productize/project/context.md") {
		t.Fatalf("expected unmarked context doc to be skipped: %#v", result.Skipped)
	}
	if content := readTestFile(t, root, ".productize/project/context.md"); content != "# Human Context\n" {
		t.Fatalf("expected unmarked file to remain unchanged, got %q", content)
	}

	forced, err := adoptExistingProject(context.Background(), model.ProjectAdoptionConfig{
		WorkspaceRoot: root,
		Force:         true,
	})
	if err != nil {
		t.Fatalf("adoptExistingProject(force): %v", err)
	}
	if !containsString(forced.Updated, ".productize/project/context.md") {
		t.Fatalf("expected forced context doc to be updated: %#v", forced.Updated)
	}
	if content := readTestFile(
		t,
		root,
		".productize/project/context.md",
	); !strings.Contains(
		content,
		projectKnowledgeMarker,
	) {
		t.Fatalf("expected forced file to become generated project knowledge, got %q", content)
	}
}

func TestAdoptExistingProjectIsIdempotentBeforeProductizeDirectoryExists(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestFile(t, root, "go.mod", "module example.com/app\n")
	first, err := adoptExistingProject(context.Background(), model.ProjectAdoptionConfig{WorkspaceRoot: root})
	if err != nil {
		t.Fatalf("adoptExistingProject(first): %v", err)
	}
	if len(first.Created) != 5 {
		t.Fatalf("first Created = %#v, want five documents", first.Created)
	}
	second, err := adoptExistingProject(context.Background(), model.ProjectAdoptionConfig{WorkspaceRoot: root})
	if err != nil {
		t.Fatalf("adoptExistingProject(second): %v", err)
	}
	if len(second.Unchanged) != 5 || len(second.Updated) != 0 {
		t.Fatalf("second adoption was not idempotent: %#v", second)
	}
}

func TestAdoptExistingProjectIsByteDeterministicAcrossCreationOrders(t *testing.T) {
	t.Parallel()

	first := t.TempDir()
	second := t.TempDir()
	files := []struct {
		path    string
		content string
	}{
		{path: "services/api/go.mod", content: "module example.com/api\n"},
		{path: "apps/web/package.json", content: `{"scripts":{"test":"vitest"},"dependencies":{"react":"19"}}`},
		{path: "docs/architecture.md", content: "# Design\n\n## Architecture\n\nStable layout.\n"},
	}
	for _, file := range files {
		writeTestFile(t, first, file.path, file.content)
	}
	for index := len(files) - 1; index >= 0; index-- {
		writeTestFile(t, second, files[index].path, files[index].content)
	}

	firstResult, err := adoptExistingProject(context.Background(), model.ProjectAdoptionConfig{WorkspaceRoot: first})
	if err != nil {
		t.Fatalf("adopt first repository: %v", err)
	}
	secondResult, err := adoptExistingProject(context.Background(), model.ProjectAdoptionConfig{WorkspaceRoot: second})
	if err != nil {
		t.Fatalf("adopt second repository: %v", err)
	}
	if firstResult.Inventory.Checksum != secondResult.Inventory.Checksum ||
		firstResult.SourceChecksum != secondResult.SourceChecksum {
		t.Fatalf("deterministic checksums differ:\nfirst=%#v\nsecond=%#v", firstResult, secondResult)
	}
	for _, name := range []string{
		model.ProjectContextFileName,
		model.ProjectConventionsName,
		model.ProjectArchitectureName,
		model.ProjectDecisionsFileName,
		model.ProjectConstraintsName,
	} {
		firstContent := readTestFile(t, first, filepath.ToSlash(filepath.Join(".productize", "project", name)))
		secondContent := readTestFile(t, second, filepath.ToSlash(filepath.Join(".productize", "project", name)))
		if firstContent != secondContent {
			t.Fatalf("%s differs by creation order\nfirst:\n%s\nsecond:\n%s", name, firstContent, secondContent)
		}
	}
}

func TestAdoptExistingProjectRendersInventoryDocumentationAndRepositoryADRs(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestFile(t, root, ".productize/project/manual.md", "# Human-owned guidance\n")
	writeTestFile(t, root, "pnpm-lock.yaml", "lockfileVersion: '9.0'\n")
	writeTestFile(t, root, "apps/web/package.json", `{
  "scripts":{"build":"vite build","test":"vitest"},
  "dependencies":{"react":"19"},
  "devDependencies":{"vite":"7"}
}`)
	writeTestFile(t, root, "services/api/go.mod", "module example.com/api\n")
	writeTestFile(t, root, "workers/jobs/pyproject.toml", `
[project]
name = "jobs"
dependencies = ["fastapi", "pytest"]
`)
	writeTestFile(t, root, "crates/domain/Cargo.toml", `
[package]
name = "domain"
version = "0.1.0"
`)
	writeTestFile(t, root, ".github/workflows/verify.yml", "name: Verify\n")
	writeTestFile(t, root, "docs/system.md", `# System

## Architecture

Requests flow from the web app to the API.

### Internals

The API owns validation.

## Security

All external input must be validated.
`)
	writeTestFile(t, root, "docs/adrs/ADR-004.md", `# ADR-004: Keep validation at boundaries

## Status

Accepted

## Decision

Validate input at service boundaries.

## Constraints

- Services must reject malformed input.
`)
	writeTestFile(t, root, "docs/adrs/ADR-005.md", `# ADR-005: Consider shared validation

## Status

Proposed

## Decision

Evaluate a shared validation service.
`)

	result, err := adoptExistingProject(context.Background(), model.ProjectAdoptionConfig{WorkspaceRoot: root})
	if err != nil {
		t.Fatalf("adoptExistingProject: %v", err)
	}
	if result.ImportedRepositoryADRs != 1 {
		t.Fatalf("ImportedRepositoryADRs = %d, want 1", result.ImportedRepositoryADRs)
	}
	if result.PromotedADRs != 0 {
		t.Fatalf("PromotedADRs = %d, want workflow-only count 0", result.PromotedADRs)
	}
	if got, want := result.Inventory.UnitsDetected, 4; got != want {
		t.Fatalf("UnitsDetected = %d, want %d", got, want)
	}
	if got := readTestFile(t, root, ".productize/project/manual.md"); got != "# Human-owned guidance\n" {
		t.Fatalf("manual.md changed: %q", got)
	}

	contextDoc := readTestFile(t, root, ".productize/project/context.md")
	for _, snippet := range []string{
		"## Knowledge Coverage",
		"Inventory checksum:",
		"`apps/web` (node)",
		"`services/api` (go)",
		"`workers/jobs` (python)",
		"`crates/domain` (rust)",
	} {
		if !strings.Contains(contextDoc, snippet) {
			t.Fatalf("context.md missing %q\n%s", snippet, contextDoc)
		}
	}
	conventions := readTestFile(t, root, ".productize/project/conventions.md")
	if !strings.Contains(conventions, "### `apps/web`") || !strings.Contains(conventions, "`pnpm build`") ||
		!strings.Contains(conventions, ".github/workflows/verify.yml") {
		t.Fatalf("conventions.md missing working-directory-qualified commands\n%s", conventions)
	}
	architecture := readTestFile(t, root, ".productize/project/architecture.md")
	if !strings.Contains(architecture, "Requests flow from the web app to the API.") ||
		!strings.Contains(architecture, "###### Internals") {
		t.Fatalf("architecture.md missing safely imported architecture\n%s", architecture)
	}
	decisions := readTestFile(t, root, ".productize/project/decisions.md")
	if !strings.Contains(decisions, "Validate input at service boundaries.") ||
		!strings.Contains(decisions, "ADR-005") ||
		!strings.Contains(decisions, "status `proposed`") {
		t.Fatalf("decisions.md missing canonical/non-canonical repository ADRs\n%s", decisions)
	}
	constraints := readTestFile(t, root, ".productize/project/constraints.md")
	if !strings.Contains(constraints, "All external input must be validated.") ||
		!strings.Contains(constraints, "Services must reject malformed input.") {
		t.Fatalf("constraints.md missing imported constraints\n%s", constraints)
	}

	second, err := adoptExistingProject(context.Background(), model.ProjectAdoptionConfig{WorkspaceRoot: root})
	if err != nil {
		t.Fatalf("adoptExistingProject(second): %v", err)
	}
	if len(second.Unchanged) != 5 || len(second.Created) != 0 || len(second.Updated) != 0 {
		t.Fatalf("second adoption was not idempotent: %#v", second)
	}
}

func TestAdoptExistingProjectHonorsConfiguredExclusionsAndDocumentLimit(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestFile(t, root, ".productize/config.toml", `[project_knowledge]
exclude = ["fixtures/**"]
max_document_bytes = 800
`)
	writeTestFile(t, root, "go.mod", "module example.com/app\n")
	writeTestFile(t, root, "fixtures/generated/package.json", `{"scripts":{"build":"ignored"}}`)
	writeTestFile(
		t,
		root,
		"docs/architecture.md",
		"# Design\n\n## Architecture\n\n"+strings.Repeat("A durable architectural statement. ", 200),
	)

	result, err := adoptExistingProject(context.Background(), model.ProjectAdoptionConfig{WorkspaceRoot: root})
	if err != nil {
		t.Fatalf("adoptExistingProject: %v", err)
	}
	if result.Inventory.UnitsDetected != 1 {
		t.Fatalf("UnitsDetected = %d, expected excluded fixture to be absent", result.Inventory.UnitsDetected)
	}
	if !containsDiagnostic(result.Diagnostics, "generated_document_truncated") {
		t.Fatalf("expected generated document limit diagnostic: %#v", result.Diagnostics)
	}
	for _, name := range []string{
		model.ProjectContextFileName,
		model.ProjectConventionsName,
		model.ProjectArchitectureName,
		model.ProjectDecisionsFileName,
		model.ProjectConstraintsName,
	} {
		content := readTestFile(t, root, filepath.ToSlash(filepath.Join(".productize", "project", name)))
		if len(content) > 800 {
			t.Fatalf("%s size = %d, want <= 800", name, len(content))
		}
		if !strings.Contains(content, projectKnowledgeMarker) {
			t.Fatalf("%s lost generated ownership marker after truncation", name)
		}
	}
}

func TestAdoptExistingProjectLimitsWorkflowSourcesAndPreservesValidSiblings(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestFile(t, root, ".productize/config.toml", `[project_knowledge]
max_source_bytes = 256
max_section_bytes = 48
max_document_bytes = 32768
`)
	writeTestFile(t, root, "go.mod", "module example.com/app\n")
	writeTestFile(t, root, ".productize/tasks/feature/adrs/adr-001.md", acceptedADR("Keep valid sibling"))
	writeTestFile(t, root, ".productize/tasks/feature/adrs/adr-002.md", `# ADR-002: Oversized source

## Status

Accepted

## Decision

`+strings.Repeat("oversized decision ", 80)+"\n")
	writeTestFile(t, root, ".productize/tasks/feature/memory/MEMORY.md", `# Workflow Memory

## Shared Decisions

- `+strings.Repeat("durable memory ", 12)+`
`)

	result, err := adoptExistingProject(context.Background(), model.ProjectAdoptionConfig{WorkspaceRoot: root})
	if err != nil {
		t.Fatalf("adoptExistingProject: %v", err)
	}
	if result.PromotedADRs != 1 {
		t.Fatalf("PromotedADRs = %d, want one valid sibling", result.PromotedADRs)
	}
	if !containsDiagnostic(result.Diagnostics, "workflow_adr_source_too_large") ||
		!containsDiagnostic(result.Diagnostics, "workflow_memory_section_truncated") {
		t.Fatalf("expected workflow limit diagnostics: %#v", result.Diagnostics)
	}
	if result.Inventory.UnresolvedFindings < 2 {
		t.Fatalf("UnresolvedFindings = %d, want workflow findings included", result.Inventory.UnresolvedFindings)
	}
	decisions := readTestFile(t, root, ".productize/project/decisions.md")
	if !strings.Contains(decisions, "Keep valid sibling") ||
		!strings.Contains(decisions, "[Truncated by Productize]") {
		t.Fatalf("partial workflow knowledge was not preserved\n%s", decisions)
	}
}

func containsDiagnostic(values []model.ProjectKnowledgeDiagnostic, code string) bool {
	for _, value := range values {
		if value.Code == code {
			return true
		}
	}
	return false
}

func acceptedADR(title string) string {
	return "# ADR-001: " + title + "\n\n## Status\n\nAccepted\n\n## Decision\n\nUse it.\n"
}

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func readTestFile(t *testing.T, root, rel string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(content)
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
