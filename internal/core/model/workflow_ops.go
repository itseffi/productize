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
	WorkspaceRoot       string   `json:"workspace_root"`
	ProjectDir          string   `json:"project_dir"`
	Created             []string `json:"created"`
	Updated             []string `json:"updated"`
	Unchanged           []string `json:"unchanged"`
	Skipped             []string `json:"skipped"`
	Warnings            []string `json:"warnings"`
	SourceChecksum      string   `json:"source_checksum"`
	Degraded            bool     `json:"degraded"`
	PromotedADRs        int      `json:"promoted_adrs"`
	PromotedMemoryItems int      `json:"promoted_memory_items"`
}

// ProjectKnowledgeRefreshResult describes a deterministic refresh of the
// generated project knowledge read models under .productize/project.
type ProjectKnowledgeRefreshResult struct {
	Updated        []string `json:"updated"`
	Unchanged      []string `json:"unchanged"`
	Skipped        []string `json:"skipped"`
	Warnings       []string `json:"warnings"`
	SourceChecksum string   `json:"source_checksum"`
	Degraded       bool     `json:"degraded"`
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
