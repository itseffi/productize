package core

import (
	"context"
	"os"
	"path/filepath"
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

	inventory := readTestFile(t, root, ".productize/project/inventory.md")
	for _, snippet := range []string{
		"`go.mod`",
		"`package.json`",
		"`pnpm-lock.yaml`",
		"`make verify`",
		"`pnpm build`",
		"`AGENTS.md`",
		"Active workflows: 1",
		"Archived workflows: 1",
	} {
		if !strings.Contains(inventory, snippet) {
			t.Fatalf("expected inventory to include %q\n%s", snippet, inventory)
		}
	}
	if strings.Contains(inventory, "node_modules") || strings.Contains(inventory, ".productize/runs") {
		t.Fatalf("expected inventory to omit ignored directories\n%s", inventory)
	}

	decisions := readTestFile(t, root, ".productize/project/decisions.md")
	for _, snippet := range []string{
		"feature/adrs/adr-001.md",
		"Use project context",
		"_archived/1700000000-old/adrs/adr-002.md",
		"Keep archived decisions visible",
		"Use durable context before planning.",
		"Existing Makefile owns verification.",
		"Context can go stale.",
		"Refresh before a major workflow.",
	} {
		if !strings.Contains(decisions, snippet) {
			t.Fatalf("expected decisions to include %q\n%s", snippet, decisions)
		}
	}
	if strings.Contains(decisions, "task-local detail") || strings.Contains(decisions, "Ignore this current state") {
		t.Fatalf("expected decisions to omit task-local or non-durable memory\n%s", decisions)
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
