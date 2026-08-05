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

// RefreshProjectKnowledge regenerates the canonical project knowledge read
// models and reports which documents changed, remained identical, or could not
// be overwritten safely.
func RefreshProjectKnowledge(
	ctx context.Context,
	workspaceRoot string,
) (*model.ProjectKnowledgeRefreshResult, error) {
	promoted, err := PromoteProjectKnowledge(ctx, workspaceRoot)
	result := emptyProjectKnowledgeRefreshResult()
	if promoted == nil {
		result.Degraded = err != nil
		return result, err
	}
	updated := append([]string{}, promoted.Created...)
	updated = append(updated, promoted.Updated...)
	sort.Strings(updated)
	result = &model.ProjectKnowledgeRefreshResult{
		Updated:                updated,
		Unchanged:              append([]string{}, promoted.Unchanged...),
		Skipped:                append([]string{}, promoted.Skipped...),
		Warnings:               append([]string{}, promoted.Warnings...),
		SourceChecksum:         promoted.SourceChecksum,
		Degraded:               promoted.Degraded || err != nil,
		Inventory:              promoted.Inventory,
		Diagnostics:            append([]model.ProjectKnowledgeDiagnostic{}, promoted.Diagnostics...),
		ImportedRepositoryADRs: promoted.ImportedRepositoryADRs,
	}
	return result, err
}

func emptyProjectKnowledgeRefreshResult() *model.ProjectKnowledgeRefreshResult {
	return &model.ProjectKnowledgeRefreshResult{
		Updated:     []string{},
		Unchanged:   []string{},
		Skipped:     []string{},
		Warnings:    []string{},
		Diagnostics: []model.ProjectKnowledgeDiagnostic{},
	}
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

	refreshed, err := RefreshProjectKnowledge(ctx, workspaceRoot)
	if err != nil {
		warning := fmt.Sprintf("project knowledge refresh failed: %v", err)
		if refreshed == nil {
			refreshed = emptyProjectKnowledgeRefreshResult()
		}
		refreshed.Degraded = true
		refreshed.Warnings = append(refreshed.Warnings, warning)
		result.ProjectKnowledge = refreshed
		result.ProjectKnowledgeWarnings = append(result.ProjectKnowledgeWarnings, warning)
		return
	}
	if refreshed == nil {
		return
	}

	result.ProjectKnowledge = refreshed
	result.ProjectKnowledgeUpdated = append([]string(nil), refreshed.Updated...)
	result.ProjectKnowledgeWarnings = append(result.ProjectKnowledgeWarnings, refreshed.Warnings...)
}
