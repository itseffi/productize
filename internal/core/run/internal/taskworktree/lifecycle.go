// Package taskworktree manages Productize-owned Git worktrees used to isolate
// concurrently executed PRD tasks.
package taskworktree

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	productizeconfig "github.com/itseffi/productize/internal/config"
)

var (
	// ErrDirtyWorkspace indicates that a caller-owned checkout has local changes.
	ErrDirtyWorkspace = errors.New("task worktree: workspace is not clean")
	// ErrDetachedHEAD indicates that the original checkout is not on a branch.
	ErrDetachedHEAD = errors.New("task worktree: workspace has detached HEAD")
	// ErrOriginalChanged indicates that finalization cannot safely update the
	// original checkout because it changed since preflight.
	ErrOriginalChanged = errors.New("task worktree: original checkout changed")
	// ErrMergeConflict indicates that Git found conflicting paths while merging
	// a task branch into the Productize-owned integration worktree.
	ErrMergeConflict = errors.New("task worktree: merge conflict")
)

const mergeCleanupTimeout = 15 * time.Second

// Options identifies one parallel task run. WorktreesRoot is optional; when
// omitted, Productize uses ~/.productize/worktrees.
type Options struct {
	WorkspaceRoot string
	WorktreesRoot string
	RunID         string
	TaskIDs       []string
}

// RepositoryState is the immutable original-checkout state captured by
// Preflight and required by Finalize.
type RepositoryState struct {
	WorkspaceRoot string
	Branch        string
	HEAD          string
}

// TaskLayout contains the deterministic branch and checkout assigned to one
// task.
type TaskLayout struct {
	TaskID       string
	Branch       string
	WorktreePath string
}

// Layout contains all Productize-owned paths and branches for one run.
type Layout struct {
	RunRoot             string
	IntegrationBranch   string
	IntegrationWorktree string
	Tasks               []TaskLayout
}

// Lifecycle owns the isolated Git resources for one parallel task run.
// Its plan is immutable after Preflight and its methods are safe to call from
// a coordinator that serializes Git lifecycle transitions.
type Lifecycle struct {
	git       gitRunner
	start     RepositoryState
	layout    Layout
	tasks     map[string]TaskLayout
	taskBases map[string]string
}

// CheckoutResult describes a created or resumed Productize-owned checkout.
type CheckoutResult struct {
	Branch       string
	WorktreePath string
	HEAD         string
	Current      bool
}

// CommitResult describes the task branch after CommitTask returns.
type CommitResult struct {
	TaskID  string
	Commit  string
	Changed bool
}

// IntegrationCommitResult describes the integration branch after
// CommitIntegration returns.
type IntegrationCommitResult struct {
	Commit  string
	Changed bool
}

// MergeResult describes one task branch merged into the integration branch.
type MergeResult struct {
	TaskID            string
	TaskCommit        string
	IntegrationCommit string
}

// MergeConflictError records the conflicting repository-relative paths. The
// integration worktree is clean again before this error is returned.
type MergeConflictError struct {
	TaskID string
	Paths  []string
}

// TaskMemoryIsolationError reports shared or cross-task memory files changed
// by one isolated task checkout.
type TaskMemoryIsolationError struct {
	TaskID string
	Paths  []string
}

func (e *TaskMemoryIsolationError) Error() string {
	if e == nil {
		return "task worktree: task memory isolation violated"
	}
	return fmt.Sprintf(
		"task worktree: task %s changed memory outside its task-local file: %s",
		e.TaskID,
		strings.Join(e.Paths, ", "),
	)
}

func (e *MergeConflictError) Error() string {
	if e == nil {
		return ErrMergeConflict.Error()
	}
	if len(e.Paths) == 0 {
		return fmt.Sprintf("%s while merging %s", ErrMergeConflict, e.TaskID)
	}
	return fmt.Sprintf("%s while merging %s: %s", ErrMergeConflict, e.TaskID, strings.Join(e.Paths, ", "))
}

// Unwrap supports errors.Is(err, ErrMergeConflict).
func (*MergeConflictError) Unwrap() error { return ErrMergeConflict }

// FinalizeResult describes the safe fast-forward of the original checkout.
type FinalizeResult struct {
	PreviousHEAD string
	FinalHEAD    string
	Current      bool
}

// TaskOutcome controls cleanup. Only successful, clean task worktrees are
// removed; failed and conflicted worktrees are retained for diagnosis.
type TaskOutcome string

const (
	TaskSucceeded  TaskOutcome = "succeeded"
	TaskFailed     TaskOutcome = "failed"
	TaskConflicted TaskOutcome = "conflicted"
)

// CleanupResult reports which resources were removed or retained.
type CleanupResult struct {
	Removed  []string
	Retained []string
}

// Preflight validates a clean, branch-attached Git repository and produces a
// deterministic Productize-owned worktree plan without writing anything.
func Preflight(ctx context.Context, opts Options) (*Lifecycle, error) {
	return preflightWithRunner(ctx, opts, commandGitRunner{})
}

func preflightWithRunner(ctx context.Context, opts Options, runner gitRunner) (*Lifecycle, error) {
	if runner == nil {
		return nil, errors.New("task worktree: missing Git runner")
	}
	if strings.TrimSpace(opts.RunID) == "" {
		return nil, errors.New("task worktree: run ID is required")
	}
	start, err := resolveStartState(ctx, runner, opts.WorkspaceRoot)
	if err != nil {
		return nil, err
	}
	layout, tasks, err := buildLayout(opts, start.WorkspaceRoot)
	if err != nil {
		return nil, err
	}
	lifecycle := &Lifecycle{
		git:       runner,
		start:     start,
		layout:    layout,
		tasks:     tasks,
		taskBases: make(map[string]string, len(tasks)),
	}
	if err := lifecycle.validateOwnedResources(ctx); err != nil {
		return nil, err
	}
	return lifecycle, nil
}

func resolveStartState(ctx context.Context, runner gitRunner, workspaceRoot string) (RepositoryState, error) {
	root, err := canonicalDirectory(workspaceRoot)
	if err != nil {
		return RepositoryState{}, fmt.Errorf("task worktree: resolve workspace root: %w", err)
	}
	repoRoot, err := runner.output(ctx, root, "rev-parse", "--show-toplevel")
	if err != nil {
		return RepositoryState{}, fmt.Errorf("task worktree: resolve Git repository root: %w", err)
	}
	canonicalRepoRoot, err := canonicalDirectory(strings.TrimSpace(repoRoot))
	if err != nil {
		return RepositoryState{}, fmt.Errorf("task worktree: resolve Git top level: %w", err)
	}
	if canonicalRepoRoot != root {
		return RepositoryState{}, fmt.Errorf(
			"task worktree: workspace root %q is not Git top level %q",
			root,
			canonicalRepoRoot,
		)
	}

	branch, err := runner.output(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		if isExitCode(err, 1) {
			return RepositoryState{}, ErrDetachedHEAD
		}
		return RepositoryState{}, fmt.Errorf("task worktree: resolve current branch: %w", err)
	}
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return RepositoryState{}, ErrDetachedHEAD
	}
	head, err := revParseHEAD(ctx, runner, root)
	if err != nil {
		return RepositoryState{}, err
	}
	if err := requireClean(ctx, runner, root); err != nil {
		return RepositoryState{}, err
	}
	return RepositoryState{WorkspaceRoot: root, Branch: branch, HEAD: head}, nil
}

func buildLayout(opts Options, root string) (Layout, map[string]TaskLayout, error) {
	worktreesRoot, err := resolveWorktreesRoot(opts.WorktreesRoot)
	if err != nil {
		return Layout{}, nil, err
	}
	if pathWithin(worktreesRoot, root) {
		return Layout{}, nil, fmt.Errorf(
			"task worktree: worktrees root %q must be outside workspace %q",
			worktreesRoot,
			root,
		)
	}
	workspaceKey := safeComponent(filepath.Base(root)) + "-" + shortHash(root)
	runKey := safeComponent(opts.RunID) + "-" + shortHash(opts.RunID)
	runRoot := filepath.Join(worktreesRoot, workspaceKey, runKey)
	branchPrefix := "productize/" + runKey

	taskIDs, err := normalizeTaskIDs(opts.TaskIDs)
	if err != nil {
		return Layout{}, nil, err
	}
	layout := Layout{
		RunRoot:             runRoot,
		IntegrationBranch:   branchPrefix + "/integration",
		IntegrationWorktree: filepath.Join(runRoot, "integration"),
		Tasks:               make([]TaskLayout, 0, len(taskIDs)),
	}
	tasks := make(map[string]TaskLayout, len(taskIDs))
	usedKeys := make(map[string]string, len(taskIDs))
	for _, taskID := range taskIDs {
		taskKey := safeComponent(taskID)
		if prior, exists := usedKeys[taskKey]; exists {
			return Layout{}, nil, fmt.Errorf(
				"task worktree: task IDs %q and %q map to the same safe name",
				prior,
				taskID,
			)
		}
		usedKeys[taskKey] = taskID
		taskLayout := TaskLayout{
			TaskID:       taskID,
			Branch:       branchPrefix + "/task/" + taskKey,
			WorktreePath: filepath.Join(runRoot, "tasks", taskKey),
		}
		layout.Tasks = append(layout.Tasks, taskLayout)
		tasks[taskID] = taskLayout
	}

	return layout, tasks, nil
}

// StartState returns the original checkout state captured during preflight.
func (l *Lifecycle) StartState() RepositoryState { return l.start }

// Layout returns a copy of the deterministic run layout.
func (l *Lifecycle) Layout() Layout {
	result := l.layout
	result.Tasks = append([]TaskLayout(nil), l.layout.Tasks...)
	return result
}

// TaskWorktree returns the planned branch and worktree for taskID.
func (l *Lifecycle) TaskWorktree(taskID string) (TaskLayout, error) {
	return l.task(taskID)
}

// CreateIntegration creates or resumes the Productize-owned integration
// branch and worktree from the starting commit.
func (l *Lifecycle) CreateIntegration(ctx context.Context) (CheckoutResult, error) {
	checkout, err := l.createOwnedWorktree(
		ctx,
		l.layout.IntegrationWorktree,
		l.layout.IntegrationBranch,
		l.start.HEAD,
	)
	if err != nil {
		return CheckoutResult{}, err
	}
	valid, err := l.git.isAncestor(
		ctx,
		l.layout.IntegrationWorktree,
		l.start.HEAD,
		checkout.HEAD,
	)
	if err != nil {
		return CheckoutResult{}, fmt.Errorf("task worktree: validate integration base: %w", err)
	}
	if !valid {
		return CheckoutResult{}, fmt.Errorf(
			"task worktree: integration HEAD %s does not descend from starting commit %s",
			checkout.HEAD,
			l.start.HEAD,
		)
	}
	return checkout, nil
}

// CreateTask creates or resumes one Productize-owned task worktree from the
// integration branch's current HEAD. Call this after prior waves are merged.
func (l *Lifecycle) CreateTask(ctx context.Context, taskID string) (CheckoutResult, error) {
	task, err := l.task(taskID)
	if err != nil {
		return CheckoutResult{}, err
	}
	if err := l.requireOwnedCheckout(ctx, l.layout.IntegrationWorktree, l.layout.IntegrationBranch); err != nil {
		return CheckoutResult{}, fmt.Errorf("task worktree: integration checkout is not ready: %w", err)
	}
	base, err := revParseHEAD(ctx, l.git, l.layout.IntegrationWorktree)
	if err != nil {
		return CheckoutResult{}, err
	}
	checkout, err := l.createOwnedWorktree(ctx, task.WorktreePath, task.Branch, base)
	if err != nil {
		return CheckoutResult{}, err
	}
	valid, err := l.git.isAncestor(ctx, task.WorktreePath, base, checkout.HEAD)
	if err != nil {
		return CheckoutResult{}, fmt.Errorf("task worktree: validate base for %s: %w", taskID, err)
	}
	if !valid {
		return CheckoutResult{}, fmt.Errorf(
			"task worktree: task %s HEAD %s does not descend from wave base %s",
			taskID,
			checkout.HEAD,
			base,
		)
	}
	l.taskBases[task.TaskID] = base
	return checkout, nil
}

// CommitTask commits all tracked and untracked changes in an owned task
// worktree. If the agent already committed its changes, CommitTask returns the
// current task HEAD without creating an empty commit.
func (l *Lifecycle) CommitTask(ctx context.Context, taskID, message string) (CommitResult, error) {
	task, err := l.task(taskID)
	if err != nil {
		return CommitResult{}, err
	}
	if err := l.requireOwnedCheckout(ctx, task.WorktreePath, task.Branch); err != nil {
		return CommitResult{}, err
	}
	if err := l.requireTaskBase(ctx, task); err != nil {
		return CommitResult{}, err
	}
	commit, changed, err := l.commitOwnedCheckout(ctx, task.WorktreePath, message)
	if err != nil {
		return CommitResult{}, err
	}
	return CommitResult{TaskID: taskID, Commit: commit, Changed: changed}, nil
}

// CommitIntegration commits coordinator-owned changes, such as a rebuilt
// shared-memory index, in the integration worktree. A clean integration
// checkout returns its current HEAD without creating an empty commit.
func (l *Lifecycle) CommitIntegration(
	ctx context.Context,
	message string,
) (IntegrationCommitResult, error) {
	if err := l.requireOwnedCheckout(
		ctx,
		l.layout.IntegrationWorktree,
		l.layout.IntegrationBranch,
	); err != nil {
		return IntegrationCommitResult{}, err
	}
	commit, changed, err := l.commitOwnedCheckout(ctx, l.layout.IntegrationWorktree, message)
	if err != nil {
		return IntegrationCommitResult{}, err
	}
	return IntegrationCommitResult{Commit: commit, Changed: changed}, nil
}

// RequireIntegrationClean verifies that the owned integration checkout has no
// tracked or untracked changes.
func (l *Lifecycle) RequireIntegrationClean(ctx context.Context) error {
	if err := l.requireOwnedCheckout(
		ctx,
		l.layout.IntegrationWorktree,
		l.layout.IntegrationBranch,
	); err != nil {
		return err
	}
	if err := requireClean(ctx, l.git, l.layout.IntegrationWorktree); err != nil {
		return fmt.Errorf("task worktree: integration checkout: %w", err)
	}
	return nil
}

// IntegrationHEAD returns the current integration commit after validating the
// Productize-owned checkout.
func (l *Lifecycle) IntegrationHEAD(ctx context.Context) (string, error) {
	if err := l.requireOwnedCheckout(
		ctx,
		l.layout.IntegrationWorktree,
		l.layout.IntegrationBranch,
	); err != nil {
		return "", err
	}
	return revParseHEAD(ctx, l.git, l.layout.IntegrationWorktree)
}

// ValidateTaskMemoryIsolation rejects shared or cross-task memory changes in
// an isolated task checkout. memoryRoot must be repository-relative.
func (l *Lifecycle) ValidateTaskMemoryIsolation(
	ctx context.Context,
	taskID string,
	memoryRoot string,
) error {
	task, err := l.task(taskID)
	if err != nil {
		return err
	}
	if err := l.requireOwnedCheckout(ctx, task.WorktreePath, task.Branch); err != nil {
		return err
	}
	base, err := l.taskBase(task.TaskID)
	if err != nil {
		return err
	}
	paths, err := l.changedTaskPaths(ctx, task, base)
	if err != nil {
		return err
	}
	root := strings.Trim(filepath.ToSlash(filepath.Clean(memoryRoot)), "/")
	if root == "" || root == "." || strings.HasPrefix(root, "../") {
		return fmt.Errorf("task worktree: invalid repository-relative memory root %q", memoryRoot)
	}
	allowed := root + "/" + task.TaskID + ".md"
	violations := make([]string, 0)
	for _, path := range paths {
		if path != allowed && strings.HasPrefix(path, root+"/") {
			violations = append(violations, path)
		}
	}
	if len(violations) > 0 {
		sort.Strings(violations)
		return &TaskMemoryIsolationError{TaskID: task.TaskID, Paths: violations}
	}
	return nil
}

// MergeTasks merges task branches into the owned integration branch in sorted
// task-ID order. A failed merge is aborted before the method returns.
func (l *Lifecycle) MergeTasks(ctx context.Context, taskIDs []string) ([]MergeResult, error) {
	if err := l.requireOwnedCheckout(ctx, l.layout.IntegrationWorktree, l.layout.IntegrationBranch); err != nil {
		return nil, err
	}
	if err := requireClean(ctx, l.git, l.layout.IntegrationWorktree); err != nil {
		return nil, fmt.Errorf("task worktree: integration checkout: %w", err)
	}
	ordered, err := l.orderedTasks(taskIDs)
	if err != nil {
		return nil, err
	}
	results := make([]MergeResult, 0, len(ordered))
	for _, task := range ordered {
		if err := l.requireOwnedCheckout(ctx, task.WorktreePath, task.Branch); err != nil {
			return results, err
		}
		if err := requireClean(ctx, l.git, task.WorktreePath); err != nil {
			return results, fmt.Errorf("task worktree: task %s: %w", task.TaskID, err)
		}
		if err := l.requireTaskBase(ctx, task); err != nil {
			return results, err
		}
		taskCommit, err := revParseHEAD(ctx, l.git, task.WorktreePath)
		if err != nil {
			return results, err
		}
		_, mergeErr := l.git.output(
			ctx,
			l.layout.IntegrationWorktree,
			"merge",
			"--no-ff",
			"--no-edit",
			"--no-gpg-sign",
			"-m",
			"productize: merge "+task.TaskID,
			task.Branch,
		)
		if mergeErr != nil {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mergeCleanupTimeout)
			conflicts, conflictErr := l.conflictedPaths(cleanupCtx)
			abortErr := l.abortMergeIfActive(cleanupCtx)
			cancel()
			if conflictErr != nil {
				return results, errors.Join(
					fmt.Errorf("task worktree: merge %s: %w", task.TaskID, mergeErr),
					conflictErr,
					abortErr,
				)
			}
			if len(conflicts) > 0 {
				return results, errors.Join(
					&MergeConflictError{TaskID: task.TaskID, Paths: conflicts},
					abortErr,
				)
			}
			return results, errors.Join(
				fmt.Errorf("task worktree: merge %s: %w", task.TaskID, mergeErr),
				abortErr,
			)
		}
		integrationCommit, err := revParseHEAD(ctx, l.git, l.layout.IntegrationWorktree)
		if err != nil {
			return results, err
		}
		results = append(results, MergeResult{
			TaskID:            task.TaskID,
			TaskCommit:        taskCommit,
			IntegrationCommit: integrationCommit,
		})
	}
	return results, nil
}

// Finalize fast-forwards the original branch to the integration branch only
// when the original checkout is still clean, on the starting branch, and at
// the starting commit.
func (l *Lifecycle) Finalize(ctx context.Context) (FinalizeResult, error) {
	if err := l.RequireIntegrationClean(ctx); err != nil {
		return FinalizeResult{}, err
	}
	integrationHEAD, err := revParseHEAD(ctx, l.git, l.layout.IntegrationWorktree)
	if err != nil {
		return FinalizeResult{}, err
	}
	branch, err := l.git.output(ctx, l.start.WorkspaceRoot, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil || strings.TrimSpace(branch) != l.start.Branch {
		return FinalizeResult{}, fmt.Errorf("%w: expected branch %q", ErrOriginalChanged, l.start.Branch)
	}
	head, err := revParseHEAD(ctx, l.git, l.start.WorkspaceRoot)
	if err != nil {
		return FinalizeResult{}, fmt.Errorf("%w: resolve original HEAD: %v", ErrOriginalChanged, err)
	}
	if head != l.start.HEAD {
		if head == integrationHEAD {
			if err := requireClean(ctx, l.git, l.start.WorkspaceRoot); err != nil {
				return FinalizeResult{}, fmt.Errorf("%w: %v", ErrOriginalChanged, err)
			}
			return FinalizeResult{PreviousHEAD: l.start.HEAD, FinalHEAD: integrationHEAD, Current: true}, nil
		}
		return FinalizeResult{}, fmt.Errorf("%w: expected HEAD %s, found %s", ErrOriginalChanged, l.start.HEAD, head)
	}
	if err := requireClean(ctx, l.git, l.start.WorkspaceRoot); err != nil {
		return FinalizeResult{}, fmt.Errorf("%w: %v", ErrOriginalChanged, err)
	}
	if _, err := l.git.output(
		ctx,
		l.start.WorkspaceRoot,
		"merge",
		"--ff-only",
		"--no-edit",
		l.layout.IntegrationBranch,
	); err != nil {
		return FinalizeResult{}, fmt.Errorf("task worktree: fast-forward original checkout: %w", err)
	}
	finalHEAD, err := revParseHEAD(ctx, l.git, l.start.WorkspaceRoot)
	if err != nil {
		return FinalizeResult{}, err
	}
	if finalHEAD != integrationHEAD {
		return FinalizeResult{}, fmt.Errorf(
			"task worktree: final HEAD %s does not match integration HEAD %s",
			finalHEAD,
			integrationHEAD,
		)
	}
	return FinalizeResult{PreviousHEAD: head, FinalHEAD: finalHEAD}, nil
}

// Cleanup removes only successful clean task worktrees. It removes the clean
// integration worktree only after its commit is reachable from the starting
// branch. Dirty, failed, and conflicted resources are retained.
func (l *Lifecycle) Cleanup(ctx context.Context, outcomes map[string]TaskOutcome) (CleanupResult, error) {
	result := CleanupResult{}
	var cleanupErr error
	retainIntegration := false
	for _, task := range l.layout.Tasks {
		outcome, exists := outcomes[task.TaskID]
		if !exists || outcome != TaskSucceeded {
			present, err := l.managedResourcePresent(ctx, task.WorktreePath)
			if err != nil {
				cleanupErr = errors.Join(cleanupErr, err)
				result.Retained = append(result.Retained, task.WorktreePath)
				retainIntegration = true
			} else if present {
				result.Retained = append(result.Retained, task.WorktreePath)
				retainIntegration = true
			}
			continue
		}
		removed, err := l.removeCleanWorktree(
			ctx,
			task.WorktreePath,
			task.Branch,
			l.layout.IntegrationWorktree,
		)
		if removed {
			result.Removed = append(result.Removed, task.WorktreePath)
		}
		if err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
			if !removed {
				result.Retained = append(result.Retained, task.WorktreePath)
				retainIntegration = true
			}
			continue
		}
	}
	removed, retained, err := l.cleanupIntegration(ctx, retainIntegration)
	if err != nil {
		cleanupErr = errors.Join(cleanupErr, err)
	}
	if removed {
		result.Removed = append(result.Removed, l.layout.IntegrationWorktree)
	}
	if retained {
		result.Retained = append(result.Retained, l.layout.IntegrationWorktree)
	}
	sort.Strings(result.Removed)
	sort.Strings(result.Retained)
	return result, cleanupErr
}

func (l *Lifecycle) cleanupIntegration(ctx context.Context, retain bool) (bool, bool, error) {
	present, err := l.managedResourcePresent(ctx, l.layout.IntegrationWorktree)
	if err != nil {
		return false, true, err
	}
	if !present {
		return false, false, nil
	}
	if retain {
		return false, true, nil
	}
	merged, err := l.git.isAncestor(
		ctx,
		l.start.WorkspaceRoot,
		l.layout.IntegrationBranch,
		l.start.Branch,
	)
	if err != nil {
		return false, true, fmt.Errorf("task worktree: check finalized integration: %w", err)
	}
	if !merged {
		return false, true, nil
	}
	removed, err := l.removeCleanWorktree(
		ctx,
		l.layout.IntegrationWorktree,
		l.layout.IntegrationBranch,
		l.start.WorkspaceRoot,
	)
	if err != nil {
		return removed, !removed, err
	}
	return removed, false, nil
}

func (l *Lifecycle) commitOwnedCheckout(
	ctx context.Context,
	path string,
	message string,
) (string, bool, error) {
	dirty, err := isDirty(ctx, l.git, path)
	if err != nil {
		return "", false, err
	}
	if !dirty {
		head, headErr := revParseHEAD(ctx, l.git, path)
		return head, false, headErr
	}
	if strings.TrimSpace(message) == "" {
		return "", false, errors.New("task worktree: commit message is required")
	}
	if _, err := l.git.output(ctx, path, "add", "--all"); err != nil {
		return "", false, fmt.Errorf("task worktree: stage changes in %q: %w", path, err)
	}
	if _, err := l.git.output(ctx, path, "commit", "--no-gpg-sign", "-m", message); err != nil {
		return "", false, fmt.Errorf("task worktree: commit changes in %q: %w", path, err)
	}
	head, err := revParseHEAD(ctx, l.git, path)
	if err != nil {
		return "", false, err
	}
	return head, true, nil
}

func (l *Lifecycle) managedResourcePresent(ctx context.Context, path string) (bool, error) {
	worktrees, err := l.git.worktrees(ctx, l.start.WorkspaceRoot)
	if err != nil {
		return false, err
	}
	if _, registered := worktrees[path]; registered {
		return true, nil
	}
	_, err = os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, fmt.Errorf("task worktree: stat managed path %q: %w", path, err)
}

func (l *Lifecycle) validateOwnedResources(ctx context.Context) error {
	worktrees, err := l.git.worktrees(ctx, l.start.WorkspaceRoot)
	if err != nil {
		return err
	}
	resources := []struct {
		path   string
		branch string
	}{{l.layout.IntegrationWorktree, l.layout.IntegrationBranch}}
	for _, task := range l.layout.Tasks {
		resources = append(resources, struct {
			path   string
			branch string
		}{task.WorktreePath, task.Branch})
	}
	for _, resource := range resources {
		if err := validateOwnedResource(
			ctx,
			l.git,
			l.start.WorkspaceRoot,
			worktrees,
			resource.path,
			resource.branch,
		); err != nil {
			return err
		}
	}
	return nil
}

func validateOwnedResource(
	ctx context.Context,
	runner gitRunner,
	repoRoot string,
	worktrees map[string]string,
	path string,
	branch string,
) error {
	state, err := inspectOwnedResource(ctx, runner, repoRoot, worktrees, path, branch)
	if err != nil {
		return err
	}
	return validateOwnedResourceState(state)
}

type ownedResourceState struct {
	path             string
	branch           string
	registeredBranch string
	pathExists       bool
	registered       bool
	branchExists     bool
}

func inspectOwnedResource(
	ctx context.Context,
	runner gitRunner,
	repoRoot string,
	worktrees map[string]string,
	path string,
	branch string,
) (ownedResourceState, error) {
	registeredBranch, registered := worktrees[path]
	_, statErr := os.Stat(path)
	pathExists := statErr == nil
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return ownedResourceState{}, fmt.Errorf("task worktree: stat managed path %q: %w", path, statErr)
	}
	branchExists, err := runner.branchExists(ctx, repoRoot, branch)
	if err != nil {
		return ownedResourceState{}, err
	}
	return ownedResourceState{
		path:             path,
		branch:           branch,
		registeredBranch: registeredBranch,
		pathExists:       pathExists,
		registered:       registered,
		branchExists:     branchExists,
	}, nil
}

func validateOwnedResourceState(state ownedResourceState) error {
	switch {
	case !state.pathExists && !state.registered && !state.branchExists:
		return nil
	case state.pathExists && state.registered && state.branchExists && state.registeredBranch == state.branch:
		return nil
	case state.pathExists && !state.registered:
		return fmt.Errorf(
			"task worktree: managed path %q exists but is not a registered Git worktree",
			state.path,
		)
	case state.registered && state.registeredBranch != state.branch:
		return fmt.Errorf(
			"task worktree: managed path %q uses branch %q, expected %q",
			state.path,
			state.registeredBranch,
			state.branch,
		)
	case state.branchExists && !state.registered:
		return fmt.Errorf(
			"task worktree: managed branch %q exists without its expected worktree",
			state.branch,
		)
	default:
		return fmt.Errorf(
			"task worktree: inconsistent managed resource %q on branch %q",
			state.path,
			state.branch,
		)
	}
}

func (l *Lifecycle) createOwnedWorktree(
	ctx context.Context,
	path string,
	branch string,
	base string,
) (CheckoutResult, error) {
	worktrees, err := l.git.worktrees(ctx, l.start.WorkspaceRoot)
	if err != nil {
		return CheckoutResult{}, err
	}
	if err := validateOwnedResource(ctx, l.git, l.start.WorkspaceRoot, worktrees, path, branch); err != nil {
		return CheckoutResult{}, err
	}
	if registeredBranch, exists := worktrees[path]; exists && registeredBranch == branch {
		head, headErr := revParseHEAD(ctx, l.git, path)
		if headErr != nil {
			return CheckoutResult{}, headErr
		}
		return CheckoutResult{Branch: branch, WorktreePath: path, HEAD: head, Current: true}, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return CheckoutResult{}, fmt.Errorf("task worktree: create parent for %q: %w", path, err)
	}
	if _, err := l.git.output(ctx, l.start.WorkspaceRoot, "worktree", "add", "-b", branch, path, base); err != nil {
		return CheckoutResult{}, fmt.Errorf("task worktree: create %q: %w", path, err)
	}
	head, err := revParseHEAD(ctx, l.git, path)
	if err != nil {
		return CheckoutResult{}, err
	}
	return CheckoutResult{Branch: branch, WorktreePath: path, HEAD: head}, nil
}

func (l *Lifecycle) requireOwnedCheckout(ctx context.Context, path, branch string) error {
	worktrees, err := l.git.worktrees(ctx, l.start.WorkspaceRoot)
	if err != nil {
		return err
	}
	registeredBranch, ok := worktrees[path]
	if !ok {
		return fmt.Errorf("task worktree: expected managed worktree %q is not registered", path)
	}
	if registeredBranch != branch {
		return fmt.Errorf(
			"task worktree: managed worktree %q uses branch %q, expected %q",
			path,
			registeredBranch,
			branch,
		)
	}
	actualBranch, err := l.git.output(ctx, path, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return fmt.Errorf("task worktree: resolve managed branch in %q: %w", path, err)
	}
	if strings.TrimSpace(actualBranch) != branch {
		return fmt.Errorf(
			"task worktree: managed checkout %q is on branch %q, expected %q",
			path,
			strings.TrimSpace(actualBranch),
			branch,
		)
	}
	return nil
}

func (l *Lifecycle) orderedTasks(taskIDs []string) ([]TaskLayout, error) {
	seen := make(map[string]struct{}, len(taskIDs))
	result := make([]TaskLayout, 0, len(taskIDs))
	for _, taskID := range taskIDs {
		task, err := l.task(taskID)
		if err != nil {
			return nil, err
		}
		if _, exists := seen[task.TaskID]; exists {
			return nil, fmt.Errorf("task worktree: duplicate task ID %q", task.TaskID)
		}
		seen[task.TaskID] = struct{}{}
		result = append(result, task)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].TaskID < result[j].TaskID })
	return result, nil
}

func (l *Lifecycle) task(taskID string) (TaskLayout, error) {
	task, ok := l.tasks[strings.TrimSpace(taskID)]
	if !ok {
		return TaskLayout{}, fmt.Errorf("task worktree: unknown task ID %q", taskID)
	}
	return task, nil
}

func (l *Lifecycle) taskBase(taskID string) (string, error) {
	base := strings.TrimSpace(l.taskBases[strings.TrimSpace(taskID)])
	if base == "" {
		return "", fmt.Errorf("task worktree: task %s has no recorded wave base", taskID)
	}
	return base, nil
}

func (l *Lifecycle) requireTaskBase(ctx context.Context, task TaskLayout) error {
	base, err := l.taskBase(task.TaskID)
	if err != nil {
		return err
	}
	head, err := revParseHEAD(ctx, l.git, task.WorktreePath)
	if err != nil {
		return err
	}
	valid, err := l.git.isAncestor(ctx, task.WorktreePath, base, head)
	if err != nil {
		return fmt.Errorf("task worktree: validate base ancestry for %s: %w", task.TaskID, err)
	}
	if !valid {
		return fmt.Errorf(
			"task worktree: task %s HEAD %s does not descend from recorded wave base %s",
			task.TaskID,
			head,
			base,
		)
	}
	return nil
}

func (l *Lifecycle) changedTaskPaths(
	ctx context.Context,
	task TaskLayout,
	base string,
) ([]string, error) {
	tracked, err := l.git.output(
		ctx,
		task.WorktreePath,
		"diff",
		"--no-renames",
		"--name-only",
		"-z",
		base,
		"--",
	)
	if err != nil {
		return nil, fmt.Errorf("task worktree: inspect changed paths for %s: %w", task.TaskID, err)
	}
	untracked, err := l.git.output(
		ctx,
		task.WorktreePath,
		"ls-files",
		"--others",
		"--exclude-standard",
		"-z",
	)
	if err != nil {
		return nil, fmt.Errorf("task worktree: inspect untracked paths for %s: %w", task.TaskID, err)
	}
	seen := make(map[string]struct{})
	for _, path := range append(splitNUL(tracked), splitNUL(untracked)...) {
		seen[path] = struct{}{}
	}
	paths := make([]string, 0, len(seen))
	for path := range seen {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths, nil
}

func (l *Lifecycle) conflictedPaths(ctx context.Context) ([]string, error) {
	output, err := l.git.output(
		ctx,
		l.layout.IntegrationWorktree,
		"diff",
		"--name-only",
		"--diff-filter=U",
		"-z",
	)
	if err != nil {
		return nil, fmt.Errorf("task worktree: list merge conflicts: %w", err)
	}
	paths := splitNUL(output)
	sort.Strings(paths)
	return paths, nil
}

func (l *Lifecycle) abortMergeIfActive(ctx context.Context) error {
	active, err := l.git.refExists(ctx, l.layout.IntegrationWorktree, "MERGE_HEAD")
	if err != nil {
		return fmt.Errorf("task worktree: inspect failed merge: %w", err)
	}
	if !active {
		return nil
	}
	if _, err := l.git.output(ctx, l.layout.IntegrationWorktree, "merge", "--abort"); err != nil {
		return fmt.Errorf("task worktree: abort failed merge: %w", err)
	}
	return nil
}

func (l *Lifecycle) removeCleanWorktree(
	ctx context.Context,
	path string,
	branch string,
	branchDeleteDir string,
) (bool, error) {
	worktrees, err := l.git.worktrees(ctx, l.start.WorkspaceRoot)
	if err != nil {
		return false, err
	}
	registeredBranch, exists := worktrees[path]
	if !exists {
		if _, statErr := os.Stat(path); statErr == nil {
			return false, fmt.Errorf("task worktree: retain unregistered path %q", path)
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return false, fmt.Errorf("task worktree: stat %q: %w", path, statErr)
		}
		return false, nil
	}
	if registeredBranch != branch {
		return false, fmt.Errorf("task worktree: retain %q on unexpected branch %q", path, registeredBranch)
	}
	dirty, err := isDirty(ctx, l.git, path)
	if err != nil {
		return false, err
	}
	if dirty {
		return false, fmt.Errorf("task worktree: retain dirty worktree %q", path)
	}
	if _, err := l.git.output(ctx, l.start.WorkspaceRoot, "worktree", "remove", path); err != nil {
		return false, fmt.Errorf("task worktree: remove %q: %w", path, err)
	}
	if _, err := l.git.output(ctx, branchDeleteDir, "branch", "-d", branch); err != nil {
		return true, fmt.Errorf("task worktree: delete merged branch %q: %w", branch, err)
	}
	return true, nil
}

func resolveWorktreesRoot(configured string) (string, error) {
	if strings.TrimSpace(configured) != "" {
		root, err := filepath.Abs(strings.TrimSpace(configured))
		if err != nil {
			return "", fmt.Errorf("task worktree: resolve worktrees root: %w", err)
		}
		return canonicalProspectivePath(root)
	}
	homePaths, err := productizeconfig.ResolveHomePaths()
	if err != nil {
		return "", fmt.Errorf("task worktree: resolve Productize home: %w", err)
	}
	return canonicalProspectivePath(filepath.Join(homePaths.HomeDir, "worktrees"))
}

// canonicalProspectivePath resolves symlinks in the deepest existing parent
// while preserving the not-yet-created suffix. Git reports registered
// worktrees using canonical paths, so plans must use the same representation.
func canonicalProspectivePath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("task worktree: resolve prospective path %q: %w", path, err)
	}
	candidate := filepath.Clean(abs)
	suffix := make([]string, 0)
	for {
		resolved, resolveErr := filepath.EvalSymlinks(candidate)
		if resolveErr == nil {
			parts := append([]string{resolved}, suffix...)
			return filepath.Join(parts...), nil
		}
		if !errors.Is(resolveErr, os.ErrNotExist) {
			return "", fmt.Errorf("task worktree: resolve prospective path %q: %w", path, resolveErr)
		}
		parent := filepath.Dir(candidate)
		if parent == candidate {
			return "", fmt.Errorf("task worktree: no existing parent for %q", path)
		}
		suffix = append([]string{filepath.Base(candidate)}, suffix...)
		candidate = parent
	}
}

func canonicalDirectory(path string) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", errors.New("directory is required")
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%q is not a directory", resolved)
	}
	return filepath.Clean(resolved), nil
}

func pathWithin(path, parent string) bool {
	relative, err := filepath.Rel(parent, path)
	if err != nil {
		return false
	}
	return relative == "." || (relative != ".." && !strings.HasPrefix(
		relative,
		".."+string(filepath.Separator),
	))
}

func normalizeTaskIDs(taskIDs []string) ([]string, error) {
	if len(taskIDs) == 0 {
		return nil, errors.New("task worktree: at least one task ID is required")
	}
	seen := make(map[string]struct{}, len(taskIDs))
	result := make([]string, 0, len(taskIDs))
	for _, raw := range taskIDs {
		taskID := strings.TrimSpace(raw)
		if taskID == "" {
			return nil, errors.New("task worktree: task ID is required")
		}
		if _, exists := seen[taskID]; exists {
			return nil, fmt.Errorf("task worktree: duplicate task ID %q", taskID)
		}
		seen[taskID] = struct{}{}
		result = append(result, taskID)
	}
	sort.Strings(result)
	return result, nil
}

func safeComponent(value string) string {
	value = strings.TrimSpace(value)
	var builder strings.Builder
	lastDash := false
	for _, r := range value {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), r == '_':
			builder.WriteRune(unicode.ToLower(r))
			lastDash = false
		case !lastDash:
			builder.WriteByte('-')
			lastDash = true
		}
	}
	result := strings.Trim(builder.String(), "-_.")
	if result == "" {
		return "run"
	}
	return result
}

func shortHash(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:6])
}

func revParseHEAD(ctx context.Context, runner gitRunner, dir string) (string, error) {
	head, err := runner.output(ctx, dir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", fmt.Errorf("task worktree: resolve HEAD in %q: %w", dir, err)
	}
	return strings.TrimSpace(head), nil
}

func requireClean(ctx context.Context, runner gitRunner, dir string) error {
	dirty, err := isDirty(ctx, runner, dir)
	if err != nil {
		return err
	}
	if dirty {
		return fmt.Errorf("%w: %s", ErrDirtyWorkspace, dir)
	}
	return nil
}

func isDirty(ctx context.Context, runner gitRunner, dir string) (bool, error) {
	status, err := runner.output(ctx, dir, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return false, fmt.Errorf("task worktree: inspect status in %q: %w", dir, err)
	}
	return status != "", nil
}

func splitNUL(value string) []string {
	raw := strings.Split(value, "\x00")
	result := make([]string, 0, len(raw))
	for _, item := range raw {
		if item != "" {
			result = append(result, filepath.ToSlash(item))
		}
	}
	return result
}
