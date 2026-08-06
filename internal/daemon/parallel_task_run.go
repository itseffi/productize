package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	apicore "github.com/itseffi/productize/internal/api/core"
	corepkg "github.com/itseffi/productize/internal/core"
	"github.com/itseffi/productize/internal/core/memory"
	"github.com/itseffi/productize/internal/core/model"
	taskworktree "github.com/itseffi/productize/internal/core/run"
	"github.com/itseffi/productize/internal/core/subprocess"
	"github.com/itseffi/productize/internal/core/tasks"
	"github.com/itseffi/productize/internal/store/globaldb"
	eventspkg "github.com/itseffi/productize/pkg/productize/events"
	"github.com/itseffi/productize/pkg/productize/events/kinds"
)

const (
	parallelTaskManifestName  = "parallel-tasks.json"
	parallelChildDrainTimeout = 30 * time.Second
)

type parallelTaskManifest struct {
	SchemaVersion     int                          `json:"schema_version"`
	RunID             string                       `json:"run_id"`
	Status            string                       `json:"status"`
	Concurrent        int                          `json:"concurrent"`
	StartingBranch    string                       `json:"starting_branch"`
	StartingCommit    string                       `json:"starting_commit"`
	IntegrationBranch string                       `json:"integration_branch"`
	IntegrationPath   string                       `json:"integration_path"`
	Waves             [][]string                   `json:"waves"`
	Tasks             []parallelTaskManifestRecord `json:"tasks"`
	Verifications     []parallelVerificationRecord `json:"verifications,omitempty"`
	Finalized         bool                         `json:"finalized"`
	FinalCommit       string                       `json:"final_commit,omitempty"`
	NextActions       []string                     `json:"next_actions,omitempty"`
}

type parallelTaskManifestRecord struct {
	TaskID       string   `json:"task_id"`
	Dependencies []string `json:"dependencies,omitempty"`
	Status       string   `json:"status"`
	RunID        string   `json:"run_id,omitempty"`
	Branch       string   `json:"branch,omitempty"`
	WorktreePath string   `json:"worktree_path,omitempty"`
	Commit       string   `json:"commit,omitempty"`
	Error        string   `json:"error,omitempty"`
}

type parallelVerificationRecord struct {
	ID         string `json:"id"`
	Command    string `json:"command"`
	Status     string `json:"status"`
	ExitCode   int    `json:"exit_code"`
	Commit     string `json:"commit"`
	StdoutPath string `json:"stdout_path"`
	StderrPath string `json:"stderr_path"`
	Error      string `json:"error,omitempty"`
}

type parallelTaskChild struct {
	taskID string
	runID  string
	active *activeRun
}

type parallelTaskCoordinator struct {
	manager   *RunManager
	active    *activeRun
	row       *globaldb.Run
	config    *model.RuntimeConfig
	lifecycle *taskworktree.Lifecycle
	manifest  parallelTaskManifest
	waves     [][]tasks.DependencyNode
	completed map[string]struct{}
	failed    map[string]error
	outcomes  map[string]taskworktree.TaskOutcome
	mergedAny bool
}

func (m *RunManager) executeParallelTaskRun(
	active *activeRun,
	row globaldb.Run,
	runtimeCfg *model.RuntimeConfig,
) {
	fallback := m.runParallelTaskCoordinator(active, &row, runtimeCfg)
	m.finishRun(active, row, fallback)
}

func (m *RunManager) runParallelTaskCoordinator(
	active *activeRun,
	row *globaldb.Run,
	runtimeCfg *model.RuntimeConfig,
) terminalState {
	coordinator, terminal := m.prepareParallelTaskCoordinator(active, row, runtimeCfg)
	if terminal != nil {
		return *terminal
	}
	return coordinator.run()
}

func (m *RunManager) prepareParallelTaskCoordinator(
	active *activeRun,
	row *globaldb.Run,
	runtimeCfg *model.RuntimeConfig,
) (*parallelTaskCoordinator, *terminalState) {
	artifacts := active.scope.RunArtifacts()
	if err := context.Cause(active.ctx); err != nil {
		terminal := cancelledTerminalState(err)
		return nil, &terminal
	}
	if len(runtimeCfg.AddDirs) > 0 {
		terminal := failedTerminalState(
			artifacts,
			errors.New(
				"parallel task runs do not support add_dirs because shared external directories are not worktree-isolated",
			),
		)
		return nil, &terminal
	}
	if err := startScopeRuntime(active.ctx, active.scope); err != nil {
		terminal := fallbackTerminalState(artifacts, err, active.cancelWasRequested())
		return nil, &terminal
	}
	graph, err := tasks.ReadDependencyGraph(runtimeCfg.TasksDir)
	if err != nil {
		terminal := failedTerminalState(artifacts, err)
		return nil, &terminal
	}
	waves, err := graph.WavesWithOptions(runtimeCfg.Concurrent, runtimeCfg.IncludeCompleted)
	if err != nil {
		terminal := failedTerminalState(artifacts, err)
		return nil, &terminal
	}
	nodes := graph.Nodes()
	pendingTaskIDs := scheduledParallelTaskIDs(nodes, runtimeCfg.IncludeCompleted)
	lifecycle, err := taskworktree.Preflight(active.ctx, taskworktree.Options{
		WorkspaceRoot: runtimeCfg.WorkspaceRoot,
		RunID:         runtimeCfg.RunID,
		TaskIDs:       pendingTaskIDs,
	})
	if err != nil {
		terminal := failedTerminalState(artifacts, err)
		return nil, &terminal
	}
	if err := m.markParallelRunStarted(active, row, runtimeCfg, len(pendingTaskIDs)); err != nil {
		terminal := failedTerminalState(artifacts, err)
		return nil, &terminal
	}
	coordinator := &parallelTaskCoordinator{
		manager:   m,
		active:    active,
		row:       row,
		config:    runtimeCfg,
		lifecycle: lifecycle,
		manifest:  newParallelTaskManifest(runtimeCfg, lifecycle, nodes, waves),
		waves:     waves,
		completed: completedParallelTasks(nodes, runtimeCfg.IncludeCompleted),
		failed:    make(map[string]error),
		outcomes:  make(map[string]taskworktree.TaskOutcome),
	}
	if err := coordinator.persistManifest(); err != nil {
		terminal := failedTerminalState(artifacts, err)
		return nil, &terminal
	}
	return coordinator, nil
}

func (m *RunManager) markParallelRunStarted(
	active *activeRun,
	row *globaldb.Run,
	runtimeCfg *model.RuntimeConfig,
	jobsTotal int,
) error {
	row.Status = runStatusRunning
	updated, err := m.globalDB.UpdateRun(detachContext(active.ctx), *row)
	if err != nil {
		return err
	}
	*row = updated
	m.publishRunWorkspaceEvent(
		active.ctx,
		*row,
		active.workflowSlug,
		apicore.WorkspaceEventKindRunStatusChanged,
	)
	return emitParallelRunStarted(active, runtimeCfg, jobsTotal)
}

func emitParallelRunStarted(
	active *activeRun,
	runtimeCfg *model.RuntimeConfig,
	jobsTotal int,
) error {
	if active.scope == nil || active.scope.RunJournal() == nil {
		return nil
	}
	return submitSyntheticEvent(
		active.ctx,
		active.scope.RunJournal(),
		active.runID,
		eventspkg.EventKindRunStarted,
		kinds.RunStartedPayload{
			Mode:            string(runtimeCfg.Mode),
			Name:            runtimeCfg.Name,
			WorkspaceRoot:   runtimeCfg.WorkspaceRoot,
			IDE:             runtimeCfg.IDE,
			Model:           runtimeCfg.Model,
			ReasoningEffort: runtimeCfg.ReasoningEffort,
			AccessMode:      runtimeCfg.AccessMode,
			ArtifactsDir:    active.scope.RunArtifacts().RunDir,
			JobsTotal:       jobsTotal,
		},
	)
}

func (c *parallelTaskCoordinator) run() terminalState {
	artifacts := c.active.scope.RunArtifacts()
	if c.config.DryRun {
		return completedTerminalState(artifacts, "parallel task plan generated")
	}
	if _, err := c.lifecycle.CreateIntegration(c.active.ctx); err != nil {
		return failedTerminalState(artifacts, err)
	}
	c.manifest.Status = "running"
	if err := c.persistManifest(); err != nil {
		return failedTerminalState(artifacts, err)
	}
	if err := initializeParallelWorkflowMemory(c.active.ctx, c.lifecycle, c.config); err != nil {
		return c.failureTerminal(
			err,
			"Inspect the retained integration worktree and fix workflow-memory initialization failures.",
		)
	}
	if err := c.executeWaves(); err != nil {
		return c.terminalForExecutionError(err)
	}
	if !c.mergedAny && len(c.failed) > 0 {
		return c.failedTasksTerminal()
	}
	if err := refreshParallelProjectKnowledge(c.active.ctx, c.lifecycle); err != nil {
		return c.failureTerminal(
			err,
			"Inspect the retained integration worktree and fix project-knowledge refresh failures.",
		)
	}
	if err := c.verifyIntegration("verify-final"); err != nil {
		return c.failureTerminal(
			err,
			"Inspect the retained integration worktree and fix final verification failures.",
		)
	}
	if len(c.failed) > 0 {
		return c.failedTasksTerminal()
	}
	return c.finalize()
}

func (c *parallelTaskCoordinator) executeWaves() error {
	for waveIndex, wave := range c.waves {
		if err := context.Cause(c.active.ctx); err != nil {
			return err
		}
		if err := c.executeWave(waveIndex, wave); err != nil {
			return err
		}
	}
	return nil
}

func (c *parallelTaskCoordinator) executeWave(
	waveIndex int,
	wave []tasks.DependencyNode,
) error {
	runnable := c.runnableTasks(wave)
	if len(runnable) == 0 {
		return c.persistManifest()
	}
	children, err := c.startWaveChildren(runnable)
	if err != nil {
		return errors.Join(err, cancelAndWaitParallelChildren(c.active.ctx, children))
	}
	childRows, err := c.manager.waitParallelTaskChildren(c.active.ctx, children)
	if err != nil {
		return err
	}
	c.completeWaveChildren(children, childRows)
	merged, err := c.mergeWaveTasks(runnable)
	if err != nil {
		return err
	}
	if !merged {
		return c.persistManifest()
	}
	if err := rebuildParallelWorkflowMemory(c.active.ctx, c.lifecycle, c.config, waveIndex); err != nil {
		return err
	}
	if err := c.verifyIntegration(fmt.Sprintf("verify-wave-%03d", waveIndex+1)); err != nil {
		return fmt.Errorf("verify integrated task wave %d: %w", waveIndex+1, err)
	}
	return c.persistManifest()
}

func (c *parallelTaskCoordinator) runnableTasks(wave []tasks.DependencyNode) []tasks.DependencyNode {
	runnable := make([]tasks.DependencyNode, 0, len(wave))
	for _, node := range wave {
		dependency := unsatisfiedParallelDependency(node, c.completed, c.failed)
		if dependency == "" {
			runnable = append(runnable, node)
			continue
		}
		err := fmt.Errorf("blocked by dependency %s", dependency)
		c.failed[node.ID] = err
		c.outcomes[node.ID] = taskworktree.TaskFailed
		c.manifest.updateTask(node.ID, "blocked", "", "", "", "", err)
	}
	return runnable
}

func (c *parallelTaskCoordinator) startWaveChildren(
	runnable []tasks.DependencyNode,
) ([]parallelTaskChild, error) {
	children := make([]parallelTaskChild, 0, len(runnable))
	for _, node := range runnable {
		if err := context.Cause(c.active.ctx); err != nil {
			return children, err
		}
		checkout, err := c.lifecycle.CreateTask(c.active.ctx, node.ID)
		if err != nil {
			c.recordTaskFailure(node.ID, "failed", "", taskworktree.TaskFailed, err)
			continue
		}
		child, err := c.manager.startParallelTaskChild(c.active, *c.row, c.config, node.ID, checkout)
		if err != nil {
			c.recordTaskFailure(node.ID, "failed", "", taskworktree.TaskFailed, err)
			c.manifest.updateTask(node.ID, "failed", "", checkout.Branch, checkout.WorktreePath, "", err)
			continue
		}
		children = append(children, child)
		c.manifest.updateTask(
			node.ID,
			"running",
			child.runID,
			checkout.Branch,
			checkout.WorktreePath,
			"",
			nil,
		)
	}
	return children, c.persistManifest()
}

func (c *parallelTaskCoordinator) completeWaveChildren(
	children []parallelTaskChild,
	rows map[string]globaldb.Run,
) {
	for _, child := range children {
		c.completeWaveChild(child, rows[child.taskID])
	}
}

func (c *parallelTaskCoordinator) completeWaveChild(child parallelTaskChild, row globaldb.Run) {
	if row.Status != runStatusCompleted {
		err := fmt.Errorf(
			"task child run %s ended with status %s: %s",
			child.runID,
			row.Status,
			row.ErrorText,
		)
		c.recordTaskFailure(child.taskID, "failed", child.runID, taskworktree.TaskFailed, err)
		return
	}
	layout, err := c.lifecycle.TaskWorktree(child.taskID)
	if err != nil {
		c.recordTaskFailure(child.taskID, "failed", child.runID, taskworktree.TaskFailed, err)
		return
	}
	childTasksDir := model.TaskDirectoryForWorkspace(layout.WorktreePath, c.config.Name)
	completed, err := parallelTaskCompleted(childTasksDir, child.taskID)
	if err != nil || !completed {
		if err == nil {
			err = fmt.Errorf("task %s remained pending after its child run", child.taskID)
		}
		c.recordTaskFailure(child.taskID, "failed", child.runID, taskworktree.TaskFailed, err)
		return
	}
	memoryRoot, err := filepath.Rel(layout.WorktreePath, memory.Directory(childTasksDir))
	if err != nil {
		c.recordTaskFailure(child.taskID, "failed", child.runID, taskworktree.TaskFailed, err)
		return
	}
	if err := c.lifecycle.ValidateTaskMemoryIsolation(c.active.ctx, child.taskID, memoryRoot); err != nil {
		c.recordTaskFailure(child.taskID, "failed", child.runID, taskworktree.TaskFailed, err)
		return
	}
	commit, err := c.lifecycle.CommitTask(c.active.ctx, child.taskID, "productize: complete "+child.taskID)
	if err != nil {
		c.recordTaskFailure(child.taskID, "failed", child.runID, taskworktree.TaskFailed, err)
		return
	}
	c.manifest.updateTask(
		child.taskID,
		runStatusCompleted,
		child.runID,
		layout.Branch,
		layout.WorktreePath,
		commit.Commit,
		nil,
	)
}

func (c *parallelTaskCoordinator) mergeWaveTasks(runnable []tasks.DependencyNode) (bool, error) {
	merged := false
	for _, node := range runnable {
		if err := context.Cause(c.active.ctx); err != nil {
			return merged, err
		}
		if _, taskFailed := c.failed[node.ID]; taskFailed {
			continue
		}
		results, err := c.lifecycle.MergeTasks(c.active.ctx, []string{node.ID})
		if err != nil {
			c.recordTaskFailure(node.ID, "conflicted", "", taskworktree.TaskConflicted, err)
			continue
		}
		c.completed[node.ID] = struct{}{}
		c.outcomes[node.ID] = taskworktree.TaskSucceeded
		merged = true
		c.mergedAny = true
		if len(results) == 1 {
			c.manifest.updateTask(node.ID, "merged", "", "", "", results[0].TaskCommit, nil)
		}
	}
	return merged, nil
}

func (c *parallelTaskCoordinator) recordTaskFailure(
	taskID string,
	status string,
	runID string,
	outcome taskworktree.TaskOutcome,
	err error,
) {
	c.failed[taskID] = err
	c.outcomes[taskID] = outcome
	c.manifest.updateTask(taskID, status, runID, "", "", "", err)
}

func (c *parallelTaskCoordinator) verifyIntegration(label string) error {
	record, err := runParallelIntegrationVerification(
		c.active,
		c.config,
		c.lifecycle,
		label,
	)
	c.manifest.Verifications = append(c.manifest.Verifications, record)
	return err
}

func (c *parallelTaskCoordinator) terminalForExecutionError(err error) terminalState {
	if context.Cause(c.active.ctx) != nil || errors.Is(err, context.Canceled) {
		c.manifest.Status = "canceled"
		c.manifest.NextActions = []string{"Inspect retained task worktrees before restarting the workflow."}
		if persistErr := c.persistManifest(); persistErr != nil {
			err = errors.Join(err, persistErr)
		}
		return cancelledTerminalState(err)
	}
	return c.failureTerminal(err, "Inspect the retained integration worktree and task worktrees before retrying.")
}

func (c *parallelTaskCoordinator) failedTasksTerminal() terminalState {
	taskErr := parallelTaskFailures(c.failed)
	c.manifest.Status = "failed"
	c.manifest.NextActions = []string{
		"Inspect retained failed task worktrees and rerun the workflow; completed tasks will be skipped.",
	}
	if c.mergedAny {
		finalized, finalizeErr := c.lifecycle.Finalize(c.active.ctx)
		switch {
		case finalizeErr == nil:
			c.manifest.Finalized = true
			c.manifest.FinalCommit = finalized.FinalHEAD
		case errors.Is(finalizeErr, taskworktree.ErrOriginalChanged):
			c.manifest.NextActions = append(
				c.manifest.NextActions,
				fmt.Sprintf("git merge --ff-only %s", c.manifest.IntegrationBranch),
			)
		default:
			taskErr = errors.Join(taskErr, finalizeErr)
		}
	}
	_, cleanupErr := c.lifecycle.Cleanup(c.active.ctx, c.outcomes)
	if c.manifest.Finalized {
		if _, syncErr := c.manager.syncActiveWorkflow(c.active.ctx, c.active); syncErr != nil {
			cleanupErr = errors.Join(cleanupErr, syncErr)
		}
	}
	return failedTerminalState(
		c.active.scope.RunArtifacts(),
		errors.Join(taskErr, cleanupErr, c.persistManifest()),
	)
}

func (c *parallelTaskCoordinator) failureTerminal(err error, nextAction string) terminalState {
	if context.Cause(c.active.ctx) != nil || errors.Is(err, context.Canceled) {
		return c.terminalForExecutionError(err)
	}
	c.manifest.Status = "failed"
	c.manifest.NextActions = []string{nextAction}
	_, cleanupErr := c.lifecycle.Cleanup(c.active.ctx, c.outcomes)
	persistErr := c.persistManifest()
	return failedTerminalState(
		c.active.scope.RunArtifacts(),
		errors.Join(err, cleanupErr, persistErr),
	)
}

func (c *parallelTaskCoordinator) finalize() terminalState {
	finalized, err := c.lifecycle.Finalize(c.active.ctx)
	switch {
	case err == nil:
		c.manifest.Status = runStatusCompleted
		c.manifest.Finalized = true
		c.manifest.FinalCommit = finalized.FinalHEAD
	case errors.Is(err, taskworktree.ErrOriginalChanged):
		c.manifest.Status = "needs_merge"
		c.manifest.NextActions = []string{
			fmt.Sprintf("git merge --ff-only %s", c.manifest.IntegrationBranch),
		}
	default:
		return c.failureTerminal(
			err,
			"Inspect the retained integration worktree before retrying finalization.",
		)
	}
	return c.finalizeReadModels()
}

func (c *parallelTaskCoordinator) finalizeReadModels() terminalState {
	_, cleanupErr := c.lifecycle.Cleanup(c.active.ctx, c.outcomes)
	if c.manifest.Finalized {
		if _, syncErr := c.manager.syncActiveWorkflow(c.active.ctx, c.active); syncErr != nil {
			cleanupErr = errors.Join(cleanupErr, syncErr)
		}
	}
	cleanupErr = errors.Join(cleanupErr, c.persistManifest())
	if cleanupErr != nil {
		return failedTerminalState(c.active.scope.RunArtifacts(), cleanupErr)
	}
	if c.manifest.Finalized {
		return completedTerminalState(
			c.active.scope.RunArtifacts(),
			"parallel task workflow completed and fast-forwarded",
		)
	}
	return completedTerminalState(
		c.active.scope.RunArtifacts(),
		"parallel tasks verified but the original checkout changed; "+c.manifest.NextActions[0],
	)
}

func (c *parallelTaskCoordinator) persistManifest() error {
	artifacts := c.active.scope.RunArtifacts()
	if err := writeParallelTaskManifest(artifacts, c.manifest); err != nil {
		return err
	}
	if c.active.scope.RunJournal() == nil {
		return nil
	}
	return submitSyntheticEvent(
		c.active.ctx,
		c.active.scope.RunJournal(),
		c.active.runID,
		eventspkg.EventKindTaskSchedulerUpdated,
		parallelSchedulerPayload(artifacts, c.manifest),
	)
}

func parallelSchedulerPayload(
	artifacts model.RunArtifacts,
	manifest parallelTaskManifest,
) kinds.TaskSchedulerUpdatedPayload {
	payload := kinds.TaskSchedulerUpdatedPayload{
		ManifestPath:      filepath.Join(artifacts.RunDir, parallelTaskManifestName),
		Status:            manifest.Status,
		Concurrent:        manifest.Concurrent,
		StartingBranch:    manifest.StartingBranch,
		StartingCommit:    manifest.StartingCommit,
		IntegrationBranch: manifest.IntegrationBranch,
		IntegrationPath:   manifest.IntegrationPath,
		Waves:             cloneParallelWaves(manifest.Waves),
		Tasks:             make([]kinds.TaskSchedulerTaskState, 0, len(manifest.Tasks)),
		Verifications:     make([]kinds.TaskSchedulerVerification, 0, len(manifest.Verifications)),
		Finalized:         manifest.Finalized,
		FinalCommit:       manifest.FinalCommit,
		NextActions:       append([]string(nil), manifest.NextActions...),
	}
	for index := range manifest.Tasks {
		task := &manifest.Tasks[index]
		payload.Tasks = append(payload.Tasks, kinds.TaskSchedulerTaskState{
			TaskID:       task.TaskID,
			Dependencies: append([]string(nil), task.Dependencies...),
			Status:       task.Status,
			RunID:        task.RunID,
			Branch:       task.Branch,
			WorktreePath: task.WorktreePath,
			Commit:       task.Commit,
			Error:        task.Error,
		})
	}
	for _, verification := range manifest.Verifications {
		payload.Verifications = append(payload.Verifications, kinds.TaskSchedulerVerification{
			ID:         verification.ID,
			Command:    verification.Command,
			Status:     verification.Status,
			ExitCode:   verification.ExitCode,
			Commit:     verification.Commit,
			StdoutPath: verification.StdoutPath,
			StderrPath: verification.StderrPath,
			Error:      verification.Error,
		})
	}
	sort.Strings(payload.NextActions)
	return payload
}

func cloneParallelWaves(waves [][]string) [][]string {
	cloned := make([][]string, len(waves))
	for index := range waves {
		cloned[index] = append([]string(nil), waves[index]...)
	}
	return cloned
}

func (m *RunManager) startParallelTaskChild(
	parent *activeRun,
	parentRow globaldb.Run,
	baseCfg *model.RuntimeConfig,
	taskID string,
	checkout taskworktree.CheckoutResult,
) (parallelTaskChild, error) {
	workspace, err := m.globalDB.Get(parent.ctx, parentRow.WorkspaceID)
	if err != nil {
		return parallelTaskChild{}, fmt.Errorf("load parent workspace for %s: %w", taskID, err)
	}
	childCfg := baseCfg.Clone()
	childCfg.WorkspaceRoot = checkout.WorktreePath
	childCfg.TasksDir = model.TaskDirectoryForWorkspace(checkout.WorktreePath, baseCfg.Name)
	childCfg.Concurrent = 1
	childCfg.BatchSize = 1
	childCfg.TaskIDs = []string{taskID}
	childCfg.TaskMemoryLocalOnly = true
	childCfg.RunID = parallelChildRunID(parent.runID, taskID)
	childCfg.ParentRunID = parent.runID
	childCfg.DryRun = false
	childCfg.DaemonOwned = true

	run, err := m.startRun(parent.ctx, startRunSpec{
		workspace:        workspace,
		workflowID:       parent.workflowID,
		workflowSlug:     parent.workflowSlug,
		mode:             runModeTask,
		presentationMode: "detach",
		parentRunID:      parent.runID,
		runtimeCfg:       childCfg,
	})
	if err != nil {
		return parallelTaskChild{}, err
	}
	return parallelTaskChild{
		taskID: taskID,
		runID:  run.RunID,
		active: m.getActive(run.RunID),
	}, nil
}

func (m *RunManager) waitParallelTaskChildren(
	ctx context.Context,
	children []parallelTaskChild,
) (map[string]globaldb.Run, error) {
	rows := make(map[string]globaldb.Run, len(children))
	for _, child := range children {
		if child.active != nil {
			select {
			case <-child.active.done:
			case <-ctx.Done():
				drainErr := cancelAndWaitParallelChildren(ctx, children)
				return nil, errors.Join(context.Cause(ctx), drainErr)
			}
		}
		row, err := m.globalDB.GetRun(detachContext(ctx), child.runID)
		if err != nil {
			return nil, fmt.Errorf("load child run %s: %w", child.runID, err)
		}
		rows[child.taskID] = row
	}
	return rows, nil
}

func cancelParallelChildren(children []parallelTaskChild) {
	for _, child := range children {
		if child.active == nil {
			continue
		}
		child.active.markCancelRequested()
		child.active.cancel()
	}
}

func cancelAndWaitParallelChildren(ctx context.Context, children []parallelTaskChild) error {
	cancelParallelChildren(children)
	drainCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), parallelChildDrainTimeout)
	defer cancel()
	for _, child := range children {
		if child.active == nil {
			continue
		}
		select {
		case <-child.active.done:
		case <-drainCtx.Done():
			return fmt.Errorf("wait for child run %s to stop: %w", child.runID, drainCtx.Err())
		}
	}
	return nil
}

func runParallelIntegrationVerification(
	parent *activeRun,
	baseCfg *model.RuntimeConfig,
	lifecycle *taskworktree.Lifecycle,
	label string,
) (parallelVerificationRecord, error) {
	record := parallelVerificationRecord{ID: strings.TrimSpace(label), Status: "failed", ExitCode: -1}
	if err := lifecycle.RequireIntegrationClean(parent.ctx); err != nil {
		record.Error = err.Error()
		return record, err
	}
	beforeHEAD, err := lifecycle.IntegrationHEAD(parent.ctx)
	if err != nil {
		record.Error = err.Error()
		return record, err
	}
	record.Commit = beforeHEAD
	command, err := resolveParallelVerificationCommand(
		lifecycle.Layout().IntegrationWorktree,
		baseCfg.VerificationCommand,
	)
	if err != nil {
		record.Error = err.Error()
		return record, err
	}
	record.Command = command
	stdoutPath, stderrPath, exitCode, err := executeParallelVerificationCommand(
		parent.ctx,
		parent.scope.RunArtifacts(),
		lifecycle.Layout().IntegrationWorktree,
		label,
		command,
	)
	record.StdoutPath = stdoutPath
	record.StderrPath = stderrPath
	record.ExitCode = exitCode
	if err != nil {
		record.Error = err.Error()
		return record, err
	}
	if err := lifecycle.RequireIntegrationClean(parent.ctx); err != nil {
		err = fmt.Errorf("integration verification modified the checkout: %w", err)
		record.Error = err.Error()
		return record, err
	}
	afterHEAD, err := lifecycle.IntegrationHEAD(parent.ctx)
	if err != nil {
		record.Error = err.Error()
		return record, err
	}
	if afterHEAD != beforeHEAD {
		err = fmt.Errorf(
			"integration verification changed HEAD from %s to %s",
			beforeHEAD,
			afterHEAD,
		)
		record.Error = err.Error()
		return record, err
	}
	record.Status = "passed"
	return record, nil
}

func executeParallelVerificationCommand(
	ctx context.Context,
	artifacts model.RunArtifacts,
	workspaceRoot string,
	label string,
	command string,
) (string, string, int, error) {
	safeLabel := strings.NewReplacer("/", "-", "\\", "-").Replace(strings.TrimSpace(label))
	stdoutPath := filepath.Join(artifacts.RunDir, safeLabel+".out.log")
	stderrPath := filepath.Join(artifacts.RunDir, safeLabel+".err.log")
	stdout, err := os.OpenFile(stdoutPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return stdoutPath, stderrPath, -1, fmt.Errorf("create verification stdout log: %w", err)
	}
	stderr, err := os.OpenFile(stderrPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		_ = stdout.Close()
		return stdoutPath, stderrPath, -1, fmt.Errorf("create verification stderr log: %w", err)
	}
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	cmd.Dir = workspaceRoot
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := subprocess.ConfigureCommand(cmd); err != nil {
		closeErr := errors.Join(stdout.Close(), stderr.Close())
		return stdoutPath, stderrPath, -1, errors.Join(
			fmt.Errorf("configure parallel verification command: %w", err),
			closeErr,
		)
	}
	runErr := cmd.Run()
	closeErr := errors.Join(stdout.Close(), stderr.Close())
	if runErr == nil && closeErr == nil {
		return stdoutPath, stderrPath, 0, nil
	}
	exitCode := -1
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		exitCode = exitErr.ExitCode()
	}
	var commandErr error
	if runErr != nil {
		commandErr = fmt.Errorf("parallel verification command %q failed: %w", command, runErr)
	}
	return stdoutPath, stderrPath, exitCode, errors.Join(commandErr, closeErr)
}

func resolveParallelVerificationCommand(workspaceRoot string, configured string) (string, error) {
	if command := strings.TrimSpace(configured); command != "" {
		return command, nil
	}
	makefilePath := filepath.Join(workspaceRoot, "Makefile")
	if content, err := os.ReadFile(makefilePath); err == nil && makefileHasVerifyTarget(string(content)) {
		return "make verify", nil
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect Makefile verification target: %w", err)
	}
	if command, found, err := resolveNodeVerificationCommand(workspaceRoot); err != nil {
		return "", err
	} else if found {
		return command, nil
	}
	if _, err := os.Stat(filepath.Join(workspaceRoot, "go.mod")); err == nil {
		return "go test ./...", nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect Go verification target: %w", err)
	}
	if _, err := os.Stat(filepath.Join(workspaceRoot, "Cargo.toml")); err == nil {
		return "cargo test --workspace", nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect Rust verification target: %w", err)
	}
	return "", errors.New(
		"parallel task verification command is required; pass --verify-command or set tasks.run.verify_command",
	)
}

func resolveNodeVerificationCommand(workspaceRoot string) (string, bool, error) {
	content, err := os.ReadFile(filepath.Join(workspaceRoot, "package.json"))
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read package.json verification target: %w", err)
	}
	var manifest struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(content, &manifest); err != nil {
		return "", false, fmt.Errorf("parse package.json verification target: %w", err)
	}
	script := ""
	for _, candidate := range []string{"verify", "test"} {
		if strings.TrimSpace(manifest.Scripts[candidate]) != "" {
			script = candidate
			break
		}
	}
	if script == "" {
		return "", false, nil
	}
	manager := "npm"
	for _, candidate := range []struct {
		path    string
		manager string
	}{
		{path: "pnpm-lock.yaml", manager: "pnpm"},
		{path: "yarn.lock", manager: "yarn"},
		{path: "bun.lock", manager: "bun"},
		{path: "bun.lockb", manager: "bun"},
	} {
		if _, err := os.Stat(filepath.Join(workspaceRoot, candidate.path)); err == nil {
			manager = candidate.manager
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", false, fmt.Errorf("inspect Node lockfile %s: %w", candidate.path, err)
		}
	}
	return manager + " run " + script, true, nil
}

func makefileHasVerifyTarget(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "verify:") || strings.HasPrefix(trimmed, "verify :") {
			return true
		}
	}
	return false
}

func rebuildParallelWorkflowMemory(
	ctx context.Context,
	lifecycle *taskworktree.Lifecycle,
	runtimeCfg *model.RuntimeConfig,
	waveIndex int,
) error {
	integrationTasksDir := model.TaskDirectoryForWorkspace(
		lifecycle.Layout().IntegrationWorktree,
		runtimeCfg.Name,
	)
	if _, err := memory.RebuildWorkflowIndex(integrationTasksDir); err != nil {
		return fmt.Errorf("rebuild shared workflow memory after wave %d: %w", waveIndex+1, err)
	}
	if _, err := lifecycle.CommitIntegration(
		ctx,
		fmt.Sprintf("productize: integrate task memory wave %d", waveIndex+1),
	); err != nil {
		return fmt.Errorf("commit shared workflow memory after wave %d: %w", waveIndex+1, err)
	}
	return nil
}

func initializeParallelWorkflowMemory(
	ctx context.Context,
	lifecycle *taskworktree.Lifecycle,
	runtimeCfg *model.RuntimeConfig,
) error {
	integrationTasksDir := model.TaskDirectoryForWorkspace(
		lifecycle.Layout().IntegrationWorktree,
		runtimeCfg.Name,
	)
	if _, err := memory.RebuildWorkflowIndex(integrationTasksDir); err != nil {
		return fmt.Errorf("initialize shared workflow memory: %w", err)
	}
	if _, err := lifecycle.CommitIntegration(ctx, "productize: initialize workflow memory"); err != nil {
		return fmt.Errorf("commit initialized workflow memory: %w", err)
	}
	return nil
}

func refreshParallelProjectKnowledge(
	ctx context.Context,
	lifecycle *taskworktree.Lifecycle,
) error {
	if _, err := corepkg.RefreshProjectKnowledge(ctx, lifecycle.Layout().IntegrationWorktree); err != nil {
		return fmt.Errorf("refresh project knowledge in integration worktree: %w", err)
	}
	if _, err := lifecycle.CommitIntegration(ctx, "productize: refresh project knowledge"); err != nil {
		return fmt.Errorf("commit refreshed project knowledge: %w", err)
	}
	return lifecycle.RequireIntegrationClean(ctx)
}

func scheduledParallelTaskIDs(nodes []tasks.DependencyNode, includeCompleted bool) []string {
	ids := make([]string, 0, len(nodes))
	for _, node := range nodes {
		if !includeCompleted && tasks.IsTaskCompleted(model.TaskEntry{Status: node.Status}) {
			continue
		}
		ids = append(ids, node.ID)
	}
	return ids
}

func completedParallelTasks(nodes []tasks.DependencyNode, includeCompleted bool) map[string]struct{} {
	completed := make(map[string]struct{}, len(nodes))
	for _, node := range nodes {
		if !includeCompleted && tasks.IsTaskCompleted(model.TaskEntry{Status: node.Status}) {
			completed[node.ID] = struct{}{}
		}
	}
	return completed
}

func unsatisfiedParallelDependency(
	node tasks.DependencyNode,
	completed map[string]struct{},
	failed map[string]error,
) string {
	for _, dependency := range node.Dependencies {
		if _, ok := failed[dependency]; ok {
			return dependency
		}
		if _, ok := completed[dependency]; !ok {
			return dependency
		}
	}
	return ""
}

func parallelTaskCompleted(tasksDir, taskID string) (bool, error) {
	entries, err := tasks.ReadTaskEntries(tasksDir, true)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if entry.CodeFile != strings.TrimSuffix(taskID, filepath.Ext(taskID)) {
			continue
		}
		task, err := tasks.ParseTaskFile(entry.Content)
		if err != nil {
			return false, err
		}
		return tasks.IsTaskCompleted(task), nil
	}
	return false, fmt.Errorf("task %s not found in %s", taskID, tasksDir)
}

func newParallelTaskManifest(
	cfg *model.RuntimeConfig,
	lifecycle *taskworktree.Lifecycle,
	nodes []tasks.DependencyNode,
	waves [][]tasks.DependencyNode,
) parallelTaskManifest {
	start := lifecycle.StartState()
	layout := lifecycle.Layout()
	manifest := parallelTaskManifest{
		SchemaVersion:     1,
		RunID:             cfg.RunID,
		Status:            "planned",
		Concurrent:        cfg.Concurrent,
		StartingBranch:    start.Branch,
		StartingCommit:    start.HEAD,
		IntegrationBranch: layout.IntegrationBranch,
		IntegrationPath:   layout.IntegrationWorktree,
		Waves:             make([][]string, 0, len(waves)),
		Tasks:             make([]parallelTaskManifestRecord, 0, len(nodes)),
	}
	for _, wave := range waves {
		ids := make([]string, 0, len(wave))
		for _, node := range wave {
			ids = append(ids, node.ID)
		}
		manifest.Waves = append(manifest.Waves, ids)
	}
	for _, node := range nodes {
		status := runStatusPending
		if tasks.IsTaskCompleted(model.TaskEntry{Status: node.Status}) && !cfg.IncludeCompleted {
			status = runStatusCompleted
		}
		record := parallelTaskManifestRecord{
			TaskID:       node.ID,
			Dependencies: append([]string(nil), node.Dependencies...),
			Status:       status,
		}
		if taskLayout, err := lifecycle.TaskWorktree(node.ID); err == nil {
			record.Branch = taskLayout.Branch
			record.WorktreePath = taskLayout.WorktreePath
		}
		manifest.Tasks = append(manifest.Tasks, record)
	}
	return manifest
}

func (m *parallelTaskManifest) updateTask(
	taskID string,
	status string,
	runID string,
	branch string,
	worktreePath string,
	commit string,
	err error,
) {
	for idx := range m.Tasks {
		record := &m.Tasks[idx]
		if record.TaskID != taskID {
			continue
		}
		record.Status = status
		if runID != "" {
			record.RunID = runID
		}
		if branch != "" {
			record.Branch = branch
		}
		if worktreePath != "" {
			record.WorktreePath = worktreePath
		}
		if commit != "" {
			record.Commit = commit
		}
		if err != nil {
			record.Error = err.Error()
		} else {
			record.Error = ""
		}
		return
	}
}

func writeParallelTaskManifest(artifacts model.RunArtifacts, manifest parallelTaskManifest) error {
	manifest.NextActions = append([]string(nil), manifest.NextActions...)
	sort.Strings(manifest.NextActions)
	payload, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("encode parallel task manifest: %w", err)
	}
	payload = append(payload, '\n')
	path := filepath.Join(artifacts.RunDir, parallelTaskManifestName)
	tmp, err := os.CreateTemp(artifacts.RunDir, parallelTaskManifestName+".tmp-*")
	if err != nil {
		return fmt.Errorf("create parallel task manifest: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := tmp.Write(payload); err != nil {
		cleanup()
		return fmt.Errorf("write parallel task manifest: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close parallel task manifest: %w", err)
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("chmod parallel task manifest: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("replace parallel task manifest: %w", err)
	}
	return nil
}

func parallelTaskFailures(failures map[string]error) error {
	ids := make([]string, 0, len(failures))
	for taskID := range failures {
		ids = append(ids, taskID)
	}
	sort.Strings(ids)
	parts := make([]string, 0, len(ids))
	for _, taskID := range ids {
		parts = append(parts, fmt.Sprintf("%s: %v", taskID, failures[taskID]))
	}
	return fmt.Errorf("parallel task workflow failed: %s", strings.Join(parts, "; "))
}

func parallelChildRunID(parentRunID, taskID string) string {
	return strings.TrimSpace(parentRunID) + "-" + strings.TrimSpace(taskID)
}
