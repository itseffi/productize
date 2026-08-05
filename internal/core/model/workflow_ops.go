package model

import "time"

type FetchResult struct {
	Name       string
	Provider   string
	PR         string
	Round      int
	ReviewsDir string
	Total      int
}

type MigrationConfig struct {
	WorkspaceRoot string
	RootDir       string
	Name          string
	TasksDir      string
	ReviewsDir    string
	DryRun        bool
}

type MigrationResult struct {
	Target                  string
	DryRun                  bool
	FilesScanned            int
	FilesMigrated           int
	V1ToV2Migrated          int
	LegacyReviewMetaRemoved int
	FilesAlreadyFrontmatter int
	FilesSkipped            int
	FilesInvalid            int
	MigratedPaths           []string
	UnmappedTypeFiles       []string
	InvalidPaths            []string
}

type SyncConfig struct {
	WorkspaceRoot string
	RootDir       string
	Name          string
	TasksDir      string
}

type ArchiveConfig struct {
	WorkspaceRoot string
	RootDir       string
	Name          string
	TasksDir      string
	Force         bool
}

type ProjectAdoptionConfig struct {
	WorkspaceRoot string
	Excludes      []string
	DryRun        bool
	Force         bool
}

type SyncResult struct {
	Target                 string
	WorkflowsScanned       int
	WorkflowsPruned        int
	MetaCreated            int
	MetaUpdated            int
	SnapshotsUpserted      int
	TaskItemsUpserted      int
	ReviewRoundsUpserted   int
	ReviewIssuesUpserted   int
	CheckpointsUpdated     int
	LegacyArtifactsRemoved int
	SyncedPaths            []string
	PrunedWorkflows        []string
	Warnings               []string
	ProjectKnowledge       *ProjectKnowledgeRefreshResult
}

type ProjectAdoptionResult struct {
	WorkspaceRoot          string                       `json:"workspace_root"`
	ProjectDir             string                       `json:"project_dir"`
	Created                []string                     `json:"created"`
	Updated                []string                     `json:"updated"`
	Unchanged              []string                     `json:"unchanged"`
	Skipped                []string                     `json:"skipped"`
	Warnings               []string                     `json:"warnings"`
	SourceChecksum         string                       `json:"source_checksum"`
	Degraded               bool                         `json:"degraded"`
	PromotedADRs           int                          `json:"promoted_adrs"`
	ImportedRepositoryADRs int                          `json:"imported_repository_adrs"`
	PromotedMemoryItems    int                          `json:"promoted_memory_items"`
	Inventory              ProjectInventorySummary      `json:"inventory"`
	Diagnostics            []ProjectKnowledgeDiagnostic `json:"diagnostics"`
}

// ProjectInventorySummary contains deterministic repository scan counts.
type ProjectInventorySummary struct {
	Checksum               string `json:"checksum"`
	EntriesScanned         int    `json:"entries_scanned"`
	FilesDetected          int    `json:"files_detected"`
	UnitsDetected          int    `json:"units_detected"`
	CommandsDetected       int    `json:"commands_detected"`
	DocumentationDetected  int    `json:"documentation_detected"`
	AutomationDetected     int    `json:"automation_detected"`
	SectionsImported       int    `json:"sections_imported"`
	RepositoryADRsDetected int    `json:"repository_adrs_detected"`
	RepositoryADRsImported int    `json:"repository_adrs_imported"`
	UnresolvedFindings     int    `json:"unresolved_findings"`
}

// ProjectKnowledgeDiagnostic describes an actionable repository scan finding.
type ProjectKnowledgeDiagnostic struct {
	Code        string `json:"code"`
	Severity    string `json:"severity"`
	Path        string `json:"path,omitempty"`
	Message     string `json:"message"`
	Remediation string `json:"remediation,omitempty"`
}

// ProjectKnowledgeRefreshResult describes a deterministic refresh of the
// generated project knowledge read models under .productize/project.
type ProjectKnowledgeRefreshResult struct {
	Updated                []string                     `json:"updated"`
	Unchanged              []string                     `json:"unchanged"`
	Skipped                []string                     `json:"skipped"`
	Warnings               []string                     `json:"warnings"`
	SourceChecksum         string                       `json:"source_checksum"`
	Degraded               bool                         `json:"degraded"`
	Inventory              ProjectInventorySummary      `json:"inventory"`
	Diagnostics            []ProjectKnowledgeDiagnostic `json:"diagnostics"`
	ImportedRepositoryADRs int                          `json:"imported_repository_adrs"`
}

type ArchiveResult struct {
	Target               string                         `json:"target"`
	ArchiveRoot          string                         `json:"archive_root"`
	WorkflowsScanned     int                            `json:"workflows_scanned"`
	Archived             int                            `json:"archived"`
	Skipped              int                            `json:"skipped"`
	Forced               bool                           `json:"forced,omitempty"`
	CompletedTasks       int                            `json:"completed_tasks,omitempty"`
	ResolvedReviewIssues int                            `json:"resolved_review_issues,omitempty"`
	ArchivedAt           *time.Time                     `json:"archived_at,omitempty"`
	ArchivedPaths        []string                       `json:"archived_paths,omitempty"`
	SkippedPaths         []string                       `json:"skipped_paths,omitempty"`
	SkippedReasons       map[string]string              `json:"skipped_reasons,omitempty"`
	ProjectKnowledge     *ProjectKnowledgeRefreshResult `json:"project_knowledge,omitempty"`

	ProjectKnowledgeUpdated  []string `json:"project_knowledge_updated,omitempty"`
	ProjectKnowledgeWarnings []string `json:"project_knowledge_warnings,omitempty"`
}
