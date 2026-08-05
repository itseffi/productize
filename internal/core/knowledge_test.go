package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itseffi/productize/internal/core/model"
)

func TestRefreshProjectKnowledgeAfterArchivePromotesAcceptedADRs(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestFile(t, root, "go.mod", "module example.com/app\n")
	writeTestFile(t, root, ".productize/tasks/feature/adrs/adr-001.md", acceptedADR("Use durable project context"))

	result := &model.ArchiveResult{Archived: 1}
	refreshProjectKnowledgeAfterArchive(context.Background(), root, result)

	decisions := readTestFile(t, root, ".productize/project/decisions.md")
	if !strings.Contains(decisions, "adr-001.md") {
		t.Fatalf("expected decisions doc to reference the accepted ADR, got:\n%s", decisions)
	}
	if len(result.ProjectKnowledgeUpdated) == 0 {
		t.Fatal("expected archive result to record the regenerated project knowledge docs")
	}
	if !containsSuffix(result.ProjectKnowledgeUpdated, "decisions.md") {
		t.Fatalf("expected decisions.md in %v", result.ProjectKnowledgeUpdated)
	}
}

// Archiving moves the workflow directory before the refresh runs, so this
// exercises the real post-archive layout rather than simulating it in place.
func TestRefreshProjectKnowledgeAfterArchivePromotesArchivedWorkflowMemory(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestFile(t, root, "go.mod", "module example.com/app\n")
	writeTestFile(t, root, ".productize/tasks/_archived/1700000000-feature/adrs/adr-001.md",
		acceptedADR("Keep archived decisions"))
	writeTestFile(t, root, ".productize/tasks/_archived/1700000000-feature/memory/MEMORY.md",
		"# Workflow Memory\n\n## Shared Decisions\n\n- Archived memory must survive archiving.\n")

	result := &model.ArchiveResult{Archived: 1}
	refreshProjectKnowledgeAfterArchive(context.Background(), root, result)

	decisions := readTestFile(t, root, ".productize/project/decisions.md")
	if !strings.Contains(decisions, "Archived memory must survive archiving.") {
		t.Fatalf("expected archived workflow memory to be promoted, got:\n%s", decisions)
	}
}

func TestRefreshProjectKnowledgeAfterArchiveSkipsWhenNothingArchived(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestFile(t, root, "go.mod", "module example.com/app\n")
	writeTestFile(t, root, ".productize/tasks/feature/adrs/adr-001.md", acceptedADR("Should not be promoted"))

	result := &model.ArchiveResult{Archived: 0}
	refreshProjectKnowledgeAfterArchive(context.Background(), root, result)

	if _, err := os.Stat(filepath.Join(root, ".productize", "project")); !os.IsNotExist(err) {
		t.Fatalf("expected no project knowledge dir when nothing was archived, stat err = %v", err)
	}
	if len(result.ProjectKnowledgeUpdated) != 0 || len(result.ProjectKnowledgeWarnings) != 0 {
		t.Fatalf("expected untouched result, got updated=%v warnings=%v",
			result.ProjectKnowledgeUpdated, result.ProjectKnowledgeWarnings)
	}
}

func TestRefreshProjectKnowledgeAfterArchiveRecordsWarningWhenRefreshFails(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "does-not-exist")

	result := &model.ArchiveResult{Archived: 1}
	refreshProjectKnowledgeAfterArchive(context.Background(), missing, result)

	if len(result.ProjectKnowledgeWarnings) == 0 {
		t.Fatal("expected a warning when the knowledge refresh fails")
	}
	if !strings.Contains(result.ProjectKnowledgeWarnings[0], "project knowledge refresh failed") {
		t.Fatalf("unexpected warning: %q", result.ProjectKnowledgeWarnings[0])
	}
	if len(result.ProjectKnowledgeUpdated) != 0 {
		t.Fatalf("expected no updated docs on failure, got %v", result.ProjectKnowledgeUpdated)
	}
}

func containsSuffix(values []string, suffix string) bool {
	for _, value := range values {
		if strings.HasSuffix(value, suffix) {
			return true
		}
	}
	return false
}
