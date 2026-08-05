package kinds

import "time"

// TaskFileUpdatedPayload describes a rewritten task file.
type TaskFileUpdatedPayload struct {
	TasksDir  string `json:"tasks_dir"`
	TaskName  string `json:"task_name"`
	FilePath  string `json:"file_path"`
	OldStatus string `json:"old_status,omitempty"`
	NewStatus string `json:"new_status,omitempty"`
}

// TaskFileSkippedReason categorizes why a task completion was suppressed.
type TaskFileSkippedReason string

const (
	// TaskFileSkippedReasonNoWorkspaceChanges is emitted when the agent
	// session ended cleanly but did not modify any file in the workspace.
	// The task file is left at its prior status and will be re-dispatched
	// on the next run.
	TaskFileSkippedReasonNoWorkspaceChanges TaskFileSkippedReason = "no_workspace_changes"
)

// TaskFileSkippedPayload describes a task completion that was deliberately
// suppressed because no positive evidence of progress was observed.
type TaskFileSkippedPayload struct {
	TasksDir        string                `json:"tasks_dir"`
	TaskName        string                `json:"task_name"`
	FilePath        string                `json:"file_path"`
	PreservedStatus string                `json:"preserved_status,omitempty"`
	Reason          TaskFileSkippedReason `json:"reason"`
}

// TaskMetadataRefreshedPayload describes refreshed task workflow metadata.
type TaskMetadataRefreshedPayload struct {
	TasksDir  string    `json:"tasks_dir"`
	CreatedAt time.Time `json:"created_at,omitzero"`
	UpdatedAt time.Time `json:"updated_at,omitzero"`
	Total     int       `json:"total,omitempty"`
	Completed int       `json:"completed,omitempty"`
	Pending   int       `json:"pending,omitempty"`
}

// TaskSchedulerTaskState describes one task in a parallel scheduler checkpoint.
type TaskSchedulerTaskState struct {
	TaskID       string   `json:"task_id"`
	Dependencies []string `json:"dependencies,omitempty"`
	Status       string   `json:"status"`
	RunID        string   `json:"run_id,omitempty"`
	Branch       string   `json:"branch,omitempty"`
	WorktreePath string   `json:"worktree_path,omitempty"`
	Commit       string   `json:"commit,omitempty"`
	Error        string   `json:"error,omitempty"`
}

// TaskSchedulerVerification describes one enforced integration verification.
type TaskSchedulerVerification struct {
	ID         string `json:"id"`
	Command    string `json:"command"`
	Status     string `json:"status"`
	ExitCode   int    `json:"exit_code"`
	Commit     string `json:"commit"`
	StdoutPath string `json:"stdout_path"`
	StderrPath string `json:"stderr_path"`
	Error      string `json:"error,omitempty"`
}

// TaskSchedulerUpdatedPayload is a complete durable checkpoint for one
// dependency-aware parallel task scheduler run.
type TaskSchedulerUpdatedPayload struct {
	ManifestPath      string                      `json:"manifest_path"`
	Status            string                      `json:"status"`
	Concurrent        int                         `json:"concurrent"`
	StartingBranch    string                      `json:"starting_branch"`
	StartingCommit    string                      `json:"starting_commit"`
	IntegrationBranch string                      `json:"integration_branch"`
	IntegrationPath   string                      `json:"integration_path"`
	Waves             [][]string                  `json:"waves"`
	Tasks             []TaskSchedulerTaskState    `json:"tasks"`
	Verifications     []TaskSchedulerVerification `json:"verifications,omitempty"`
	Finalized         bool                        `json:"finalized"`
	FinalCommit       string                      `json:"final_commit,omitempty"`
	NextActions       []string                    `json:"next_actions,omitempty"`
}
