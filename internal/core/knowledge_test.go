package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/itseffi/productize/internal/core/model"
)

func TestRefreshProjectKnowledgeReportsDeterministicWrites(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestFile(t, root, ".productize/tasks/feature/adrs/adr-001.md", acceptedADR("Use durable project context"))

	first, err := RefreshProjectKnowledge(context.Background(), root)
	if err != nil {
		t.Fatalf("RefreshProjectKnowledge(first): %v", err)
	}
	if first.Degraded {
		t.Fatalf("expected healthy refresh, got %#v", first)
	}
	if first.SourceChecksum == "" {
		t.Fatal("expected a source checksum")
	}
	if got, want := len(first.Updated), 5; got != want {
		t.Fatalf("first updated count = %d, want %d: %#v", got, want, first.Updated)
	}

	decisionsPath := model.ProjectDecisionsPathForWorkspace(root)
	stableTime := time.Date(2026, 8, 5, 10, 0, 0, 0, time.UTC)
	if err := os.Chtimes(decisionsPath, stableTime, stableTime); err != nil {
		t.Fatalf("Chtimes(decisions.md): %v", err)
	}

	second, err := RefreshProjectKnowledge(context.Background(), root)
	if err != nil {
		t.Fatalf("RefreshProjectKnowledge(second): %v", err)
	}
	if second.Degraded {
		t.Fatalf("expected healthy idempotent refresh, got %#v", second)
	}
	if len(second.Updated) != 0 {
		t.Fatalf("expected no rewrites, got %#v", second.Updated)
	}
	if got, want := len(second.Unchanged), 5; got != want {
		t.Fatalf("unchanged count = %d, want %d: %#v", got, want, second.Unchanged)
	}
	if second.SourceChecksum != first.SourceChecksum {
		t.Fatalf("checksum changed without input changes: %q != %q", second.SourceChecksum, first.SourceChecksum)
	}
	info, err := os.Stat(decisionsPath)
	if err != nil {
		t.Fatalf("stat decisions.md: %v", err)
	}
	if !info.ModTime().Equal(stableTime) {
		t.Fatalf("decisions.md was needlessly rewritten: modtime=%s want=%s", info.ModTime(), stableTime)
	}
}

func TestRefreshProjectKnowledgeReportsProtectedFilesAsDegraded(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestFile(t, root, ".productize/project/constraints.md", "# Hand-authored constraints\n")

	result, err := RefreshProjectKnowledge(context.Background(), root)
	if err != nil {
		t.Fatalf("RefreshProjectKnowledge: %v", err)
	}
	if !result.Degraded {
		t.Fatalf("expected protected generated path to degrade refresh, got %#v", result)
	}
	if !containsString(result.Skipped, ".productize/project/constraints.md") {
		t.Fatalf("expected constraints.md to be reported as skipped: %#v", result.Skipped)
	}
	if len(result.Warnings) == 0 || !strings.Contains(result.Warnings[0], "not marked as Productize-generated") {
		t.Fatalf("expected an actionable protected-file warning: %#v", result.Warnings)
	}
	if got := readTestFile(t, root, ".productize/project/constraints.md"); got != "# Hand-authored constraints\n" {
		t.Fatalf("protected file was overwritten: %q", got)
	}
}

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
	if result.ProjectKnowledge == nil || result.ProjectKnowledge.Degraded {
		t.Fatalf("expected healthy nested refresh result, got %#v", result.ProjectKnowledge)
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
	if result.ProjectKnowledge == nil || !result.ProjectKnowledge.Degraded {
		t.Fatalf("expected degraded nested refresh result, got %#v", result.ProjectKnowledge)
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
