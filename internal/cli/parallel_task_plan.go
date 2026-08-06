package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/itseffi/productize/internal/core/model"
	taskworktree "github.com/itseffi/productize/internal/core/run"
	"github.com/itseffi/productize/internal/core/tasks"
)

type parallelTaskDryRunPlan struct {
	SchemaVersion       int                      `json:"schema_version"`
	Status              string                   `json:"status"`
	DryRun              bool                     `json:"dry_run"`
	WorkspaceRoot       string                   `json:"workspace_root"`
	Workflow            string                   `json:"workflow"`
	Concurrent          int                      `json:"concurrent"`
	StartingBranch      string                   `json:"starting_branch"`
	StartingCommit      string                   `json:"starting_commit"`
	IntegrationBranch   string                   `json:"integration_branch"`
	IntegrationWorktree string                   `json:"integration_worktree"`
	VerificationCommand string                   `json:"verification_command,omitempty"`
	Waves               [][]string               `json:"waves"`
	Tasks               []parallelTaskDryRunTask `json:"tasks"`
	MergeOrder          []string                 `json:"merge_order"`
	Finalization        string                   `json:"finalization"`
}

type parallelTaskDryRunTask struct {
	TaskID       string   `json:"task_id"`
	Dependencies []string `json:"dependencies,omitempty"`
	Status       string   `json:"status"`
	Branch       string   `json:"branch,omitempty"`
	WorktreePath string   `json:"worktree_path,omitempty"`
}

func buildParallelTaskDryRunPlan(
	ctx context.Context,
	workspaceRoot string,
	tasksDir string,
	workflow string,
	concurrent int,
	includeCompleted bool,
	verificationCommand string,
) (parallelTaskDryRunPlan, error) {
	graph, err := tasks.ReadDependencyGraph(tasksDir)
	if err != nil {
		return parallelTaskDryRunPlan{}, err
	}
	waves, err := graph.WavesWithOptions(concurrent, includeCompleted)
	if err != nil {
		return parallelTaskDryRunPlan{}, err
	}
	nodes := graph.Nodes()
	pending := make([]string, 0, len(nodes))
	for _, node := range nodes {
		if includeCompleted || !tasks.IsTaskCompleted(model.TaskEntry{Status: node.Status}) {
			pending = append(pending, node.ID)
		}
	}
	lifecycle, err := taskworktree.Preflight(ctx, taskworktree.Options{
		WorkspaceRoot: workspaceRoot,
		RunID:         "dry-run-" + strings.TrimSpace(workflow),
		TaskIDs:       pending,
	})
	if err != nil {
		return parallelTaskDryRunPlan{}, err
	}
	start := lifecycle.StartState()
	layout := lifecycle.Layout()
	verification := strings.TrimSpace(verificationCommand)
	if verification == "" {
		verification = "auto-discover"
	}
	plan := parallelTaskDryRunPlan{
		SchemaVersion:       1,
		Status:              "planned",
		DryRun:              true,
		WorkspaceRoot:       start.WorkspaceRoot,
		Workflow:            strings.TrimSpace(workflow),
		Concurrent:          concurrent,
		StartingBranch:      start.Branch,
		StartingCommit:      start.HEAD,
		IntegrationBranch:   layout.IntegrationBranch,
		IntegrationWorktree: layout.IntegrationWorktree,
		VerificationCommand: verification,
		Waves:               make([][]string, 0, len(waves)),
		Tasks:               make([]parallelTaskDryRunTask, 0, len(nodes)),
		Finalization:        "fast-forward the unchanged starting branch after final verification",
	}
	for _, wave := range waves {
		ids := make([]string, 0, len(wave))
		for _, node := range wave {
			ids = append(ids, node.ID)
			plan.MergeOrder = append(plan.MergeOrder, node.ID)
		}
		plan.Waves = append(plan.Waves, ids)
	}
	for _, node := range nodes {
		task := parallelTaskDryRunTask{
			TaskID:       node.ID,
			Dependencies: append([]string(nil), node.Dependencies...),
			Status:       node.Status,
		}
		if planned, taskErr := lifecycle.TaskWorktree(node.ID); taskErr == nil {
			task.Branch = planned.Branch
			task.WorktreePath = planned.WorktreePath
		}
		plan.Tasks = append(plan.Tasks, task)
	}
	return plan, nil
}

func writeParallelTaskDryRunPlan(
	output io.Writer,
	format string,
	plan parallelTaskDryRunPlan,
) error {
	switch model.OutputFormat(strings.TrimSpace(format)) {
	case model.OutputFormatJSON, model.OutputFormatRawJSON:
		encoder := json.NewEncoder(output)
		encoder.SetIndent("", "  ")
		return encoder.Encode(plan)
	default:
		if _, err := fmt.Fprintf(
			output,
			"parallel task plan: %s (concurrent=%d)\n",
			plan.Workflow,
			plan.Concurrent,
		); err != nil {
			return err
		}
		for index, wave := range plan.Waves {
			if _, err := fmt.Fprintf(output, "wave %d: %s\n", index+1, strings.Join(wave, ", ")); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(output, "verification: %s\n", plan.VerificationCommand); err != nil {
			return err
		}
		_, err := fmt.Fprintf(
			output,
			"integration: %s at %s\nfinalization: %s\nno changes were made\n",
			plan.IntegrationBranch,
			plan.IntegrationWorktree,
			plan.Finalization,
		)
		return err
	}
}
