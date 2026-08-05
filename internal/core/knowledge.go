package core

import (
	"context"
	"fmt"
	"sort"

	"github.com/itseffi/productize/internal/core/model"
)

// PromoteProjectKnowledge regenerates the durable project knowledge documents
// under .productize/project from the workspace's workflow ADRs and memory.
//
// It reuses the adoption scan, so accepted ADRs and workflow memory from both
// active and archived workflows are folded into the canonical documents.
// Documents that are not marked as Productize-generated are left untouched and
// surfaced as warnings, so hand-authored files are never overwritten.
func PromoteProjectKnowledge(ctx context.Context, workspaceRoot string) (*model.ProjectAdoptionResult, error) {
	return adoptExistingProject(ctx, model.ProjectAdoptionConfig{WorkspaceRoot: workspaceRoot})
}

// refreshProjectKnowledgeAfterArchive folds a freshly archived workflow's
// accepted ADRs and memory into project knowledge.
//
// Archiving has already succeeded by the time this runs, so a refresh failure is
// recorded on the result rather than returned: a stale docs refresh must not
// fail an archive that already moved files on disk.
func refreshProjectKnowledgeAfterArchive(
	ctx context.Context,
	workspaceRoot string,
	result *model.ArchiveResult,
) {
	if result == nil || result.Archived == 0 {
		return
	}

	promoted, err := PromoteProjectKnowledge(ctx, workspaceRoot)
	if err != nil {
		result.ProjectKnowledgeWarnings = append(
			result.ProjectKnowledgeWarnings,
			fmt.Sprintf("project knowledge refresh failed: %v", err),
		)
		return
	}
	if promoted == nil {
		return
	}

	updated := append([]string(nil), promoted.Created...)
	updated = append(updated, promoted.Updated...)
	sort.Strings(updated)
	result.ProjectKnowledgeUpdated = updated
	result.ProjectKnowledgeWarnings = append(result.ProjectKnowledgeWarnings, promoted.Warnings...)
}
