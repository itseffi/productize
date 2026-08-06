package taskworktree

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestPreflightBuildsDeterministicPlanWithoutWrites(t *testing.T) {
	repo := initRepository(t)
	worktreesRoot := filepath.Join(t.TempDir(), "owned-worktrees")

	lifecycle, err := Preflight(t.Context(), Options{
		WorkspaceRoot: repo,
		WorktreesRoot: worktreesRoot,
		RunID:         "Tasks Demo/Run",
		TaskIDs:       []string{"task_02", "task_01"},
	})
	if err != nil {
		t.Fatalf("Preflight() error = %v", err)
	}

	start := lifecycle.StartState()
	canonicalRepo, err := canonicalDirectory(repo)
	if err != nil {
		t.Fatalf("canonicalDirectory(repo) error = %v", err)
	}
	if start.WorkspaceRoot != canonicalRepo || start.Branch != "main" || start.HEAD == "" {
		t.Fatalf("StartState() = %#v", start)
	}
	layout := lifecycle.Layout()
	canonicalWorktreesRoot, err := canonicalProspectivePath(worktreesRoot)
	if err != nil {
		t.Fatalf("canonicalProspectivePath(worktreesRoot) error = %v", err)
	}
	if !strings.HasPrefix(layout.RunRoot, canonicalWorktreesRoot+string(filepath.Separator)) {
		t.Fatalf("RunRoot = %q, want beneath %q", layout.RunRoot, canonicalWorktreesRoot)
	}
	if got, want := layout.IntegrationBranch, "productize/tasks-demo-run-ba0cb60501ea/integration"; got != want {
		t.Fatalf("IntegrationBranch = %q, want %q", got, want)
	}
	if got, want := taskIDs(layout.Tasks), []string{"task_01", "task_02"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("task order = %v, want %v", got, want)
	}
	if _, err := os.Stat(worktreesRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Preflight wrote worktree root: stat error = %v", err)
	}

	second, err := Preflight(t.Context(), Options{
		WorkspaceRoot: repo,
		WorktreesRoot: worktreesRoot,
		RunID:         "Tasks Demo/Run",
		TaskIDs:       []string{"task_01", "task_02"},
	})
	if err != nil {
		t.Fatalf("second Preflight() error = %v", err)
	}
	if !reflect.DeepEqual(layout, second.Layout()) {
		t.Fatalf("plans differ:\nfirst:  %#v\nsecond: %#v", layout, second.Layout())
	}
}

func TestPreflightRejectsUnsafeOriginalCheckout(t *testing.T) {
	tests := []struct {
		name      string
		prepare   func(*testing.T, string) string
		wantError error
	}{
		{
			name: "dirty",
			prepare: func(t *testing.T, repo string) string {
				t.Helper()
				writeFile(t, filepath.Join(repo, "untracked.txt"), "dirty\n")
				return repo
			},
			wantError: ErrDirtyWorkspace,
		},
		{
			name: "detached head",
			prepare: func(t *testing.T, repo string) string {
				t.Helper()
				runGit(t, repo, "switch", "--detach", "HEAD")
				return repo
			},
			wantError: ErrDetachedHEAD,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := tc.prepare(t, initRepository(t))
			_, err := Preflight(t.Context(), Options{
				WorkspaceRoot: repo,
				WorktreesRoot: filepath.Join(t.TempDir(), "worktrees"),
				RunID:         "run-1",
				TaskIDs:       []string{"task_01"},
			})
			if !errors.Is(err, tc.wantError) {
				t.Fatalf("Preflight() error = %v, want errors.Is(%v)", err, tc.wantError)
			}
		})
	}
}

func TestPreflightRejectsNestedDirectoryAndManagedPathCollision(t *testing.T) {
	repo := initRepository(t)
	nested := filepath.Join(repo, "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatalf("MkdirAll(nested): %v", err)
	}
	baseOptions := Options{
		WorkspaceRoot: nested,
		WorktreesRoot: filepath.Join(t.TempDir(), "worktrees"),
		RunID:         "run-1",
		TaskIDs:       []string{"task_01"},
	}
	if _, err := Preflight(t.Context(), baseOptions); err == nil || !strings.Contains(
		err.Error(),
		"is not Git top level",
	) {
		t.Fatalf("Preflight(nested) error = %v", err)
	}

	baseOptions.WorkspaceRoot = repo
	lifecycle, err := Preflight(t.Context(), baseOptions)
	if err != nil {
		t.Fatalf("Preflight() error = %v", err)
	}
	if err := os.MkdirAll(lifecycle.Layout().IntegrationWorktree, 0o755); err != nil {
		t.Fatalf("MkdirAll(collision): %v", err)
	}
	if _, err := Preflight(t.Context(), baseOptions); err == nil || !strings.Contains(
		err.Error(),
		"not a registered Git worktree",
	) {
		t.Fatalf("Preflight(collision) error = %v", err)
	}
}

func TestPreflightRejectsWorktreesRootInsideRepository(t *testing.T) {
	repo := initRepository(t)
	_, err := Preflight(t.Context(), Options{
		WorkspaceRoot: repo,
		WorktreesRoot: filepath.Join(repo, ".productize", "worktrees"),
		RunID:         "run-1",
		TaskIDs:       []string{"task_01"},
	})
	if err == nil || !strings.Contains(err.Error(), "must be outside workspace") {
		t.Fatalf("Preflight() error = %v", err)
	}
}

func TestLifecycleCreatesCommitsMergesFinalizesAndCleansUp(t *testing.T) {
	repo := initRepository(t)
	lifecycle := preflightTestLifecycle(t, repo, []string{"task_02", "task_01"})

	integration, err := lifecycle.CreateIntegration(t.Context())
	if err != nil {
		t.Fatalf("CreateIntegration() error = %v", err)
	}
	if integration.HEAD != lifecycle.StartState().HEAD || integration.Current {
		t.Fatalf("CreateIntegration() = %#v", integration)
	}
	resumed, err := lifecycle.CreateIntegration(t.Context())
	if err != nil {
		t.Fatalf("CreateIntegration(resume) error = %v", err)
	}
	if !resumed.Current {
		t.Fatalf("CreateIntegration(resume) Current = false")
	}

	for _, taskID := range []string{"task_01", "task_02"} {
		checkout, createErr := lifecycle.CreateTask(t.Context(), taskID)
		if createErr != nil {
			t.Fatalf("CreateTask(%s) error = %v", taskID, createErr)
		}
		writeFile(t, filepath.Join(checkout.WorktreePath, taskID+".txt"), taskID+"\n")
		commit, commitErr := lifecycle.CommitTask(t.Context(), taskID, "feat: implement "+taskID)
		if commitErr != nil {
			t.Fatalf("CommitTask(%s) error = %v", taskID, commitErr)
		}
		if !commit.Changed || commit.Commit == lifecycle.StartState().HEAD {
			t.Fatalf("CommitTask(%s) = %#v", taskID, commit)
		}
	}

	merged, err := lifecycle.MergeTasks(t.Context(), []string{"task_02", "task_01"})
	if err != nil {
		t.Fatalf("MergeTasks() error = %v", err)
	}
	if got, want := mergeTaskIDs(merged), []string{"task_01", "task_02"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("merge order = %v, want %v", got, want)
	}
	for _, taskID := range []string{"task_01", "task_02"} {
		assertFileContent(t, filepath.Join(lifecycle.Layout().IntegrationWorktree, taskID+".txt"), taskID+"\n")
	}

	finalized, err := lifecycle.Finalize(t.Context())
	if err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}
	if finalized.PreviousHEAD != lifecycle.StartState().HEAD || finalized.FinalHEAD == finalized.PreviousHEAD {
		t.Fatalf("Finalize() = %#v", finalized)
	}
	for _, taskID := range []string{"task_01", "task_02"} {
		assertFileContent(t, filepath.Join(repo, taskID+".txt"), taskID+"\n")
	}
	current, err := lifecycle.Finalize(t.Context())
	if err != nil {
		t.Fatalf("Finalize(current) error = %v", err)
	}
	if !current.Current || current.FinalHEAD != finalized.FinalHEAD {
		t.Fatalf("Finalize(current) = %#v", current)
	}

	cleanup, err := lifecycle.Cleanup(t.Context(), map[string]TaskOutcome{
		"task_01": TaskSucceeded,
		"task_02": TaskSucceeded,
	})
	if err != nil {
		t.Fatalf("Cleanup() error = %v", err)
	}
	if len(cleanup.Retained) != 0 || len(cleanup.Removed) != 3 {
		t.Fatalf("Cleanup() = %#v", cleanup)
	}
	for _, removed := range cleanup.Removed {
		if _, err := os.Stat(removed); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("removed path %q still exists: %v", removed, err)
		}
	}
}

func TestLifecycleEnforcesTaskLocalMemoryChanges(t *testing.T) {
	repo := initRepository(t)
	lifecycle := preflightTestLifecycle(t, repo, []string{"task_01"})
	if _, err := lifecycle.CreateIntegration(t.Context()); err != nil {
		t.Fatalf("CreateIntegration() error = %v", err)
	}
	checkout, err := lifecycle.CreateTask(t.Context(), "task_01")
	if err != nil {
		t.Fatalf("CreateTask() error = %v", err)
	}
	memoryRoot := filepath.Join(".productize", "tasks", "demo", "memory")
	absMemoryRoot := filepath.Join(checkout.WorktreePath, memoryRoot)
	if err := os.MkdirAll(absMemoryRoot, 0o755); err != nil {
		t.Fatalf("MkdirAll(memory): %v", err)
	}
	writeFile(t, filepath.Join(absMemoryRoot, "task_01.md"), "task-local\n")
	if err := lifecycle.ValidateTaskMemoryIsolation(t.Context(), "task_01", memoryRoot); err != nil {
		t.Fatalf("ValidateTaskMemoryIsolation(task local) error = %v", err)
	}

	writeFile(t, filepath.Join(absMemoryRoot, "MEMORY.md"), "shared mutation\n")
	err = lifecycle.ValidateTaskMemoryIsolation(t.Context(), "task_01", memoryRoot)
	var isolationErr *TaskMemoryIsolationError
	if !errors.As(err, &isolationErr) {
		t.Fatalf("isolation error = %v, want *TaskMemoryIsolationError", err)
	}
	want := []string{".productize/tasks/demo/memory/MEMORY.md"}
	if got := isolationErr.Paths; !reflect.DeepEqual(got, want) {
		t.Fatalf("isolation paths = %v, want %v", got, want)
	}
}

func TestLifecycleRejectsRenamingSharedMemoryToTaskLocalMemory(t *testing.T) {
	repo := initRepository(t)
	lifecycle := preflightTestLifecycle(t, repo, []string{"task_01"})
	integration, err := lifecycle.CreateIntegration(t.Context())
	if err != nil {
		t.Fatalf("CreateIntegration() error = %v", err)
	}
	memoryRoot := filepath.Join(".productize", "tasks", "demo", "memory")
	sharedMemory := filepath.Join(integration.WorktreePath, memoryRoot, "MEMORY.md")
	if err := os.MkdirAll(filepath.Dir(sharedMemory), 0o755); err != nil {
		t.Fatalf("create shared memory directory: %v", err)
	}
	writeFile(t, sharedMemory, "shared\n")
	if _, err := lifecycle.CommitIntegration(t.Context(), "initialize memory"); err != nil {
		t.Fatalf("CommitIntegration() error = %v", err)
	}
	task, err := lifecycle.CreateTask(t.Context(), "task_01")
	if err != nil {
		t.Fatalf("CreateTask() error = %v", err)
	}
	taskMemory := filepath.Join(task.WorktreePath, memoryRoot, "task_01.md")
	if err := os.Rename(
		filepath.Join(task.WorktreePath, memoryRoot, "MEMORY.md"),
		taskMemory,
	); err != nil {
		t.Fatalf("rename shared memory: %v", err)
	}

	err = lifecycle.ValidateTaskMemoryIsolation(t.Context(), "task_01", memoryRoot)
	var isolationErr *TaskMemoryIsolationError
	if !errors.As(err, &isolationErr) {
		t.Fatalf("isolation error = %v, want *TaskMemoryIsolationError", err)
	}
	want := []string{".productize/tasks/demo/memory/MEMORY.md"}
	if got := isolationErr.Paths; !reflect.DeepEqual(got, want) {
		t.Fatalf("isolation paths = %v, want %v", got, want)
	}
}

func TestCommitTaskAcceptsAnAgentCreatedCommit(t *testing.T) {
	repo := initRepository(t)
	lifecycle := preflightTestLifecycle(t, repo, []string{"task_01"})
	if _, err := lifecycle.CreateIntegration(t.Context()); err != nil {
		t.Fatalf("CreateIntegration() error = %v", err)
	}
	task, err := lifecycle.CreateTask(t.Context(), "task_01")
	if err != nil {
		t.Fatalf("CreateTask() error = %v", err)
	}
	writeFile(t, filepath.Join(task.WorktreePath, "agent.txt"), "committed by agent\n")
	runGit(t, task.WorktreePath, "add", "--all")
	runGit(t, task.WorktreePath, "commit", "--no-gpg-sign", "-m", "agent commit")
	agentHEAD := strings.TrimSpace(runGit(t, task.WorktreePath, "rev-parse", "HEAD"))

	result, err := lifecycle.CommitTask(t.Context(), "task_01", "coordinator commit")
	if err != nil {
		t.Fatalf("CommitTask() error = %v", err)
	}
	if result.Changed || result.Commit != agentHEAD {
		t.Fatalf("CommitTask() = %#v, want existing commit %s", result, agentHEAD)
	}
}

func TestCommitIntegrationCommitsCoordinatorChangesAndAcceptsCleanState(t *testing.T) {
	repo := initRepository(t)
	lifecycle := preflightTestLifecycle(t, repo, []string{"task_01"})
	integration, err := lifecycle.CreateIntegration(t.Context())
	if err != nil {
		t.Fatalf("CreateIntegration() error = %v", err)
	}
	writeFile(t, filepath.Join(integration.WorktreePath, "shared-memory.md"), "wave one\n")
	if err := lifecycle.RequireIntegrationClean(t.Context()); !errors.Is(err, ErrDirtyWorkspace) {
		t.Fatalf("RequireIntegrationClean(dirty) error = %v, want ErrDirtyWorkspace", err)
	}

	committed, err := lifecycle.CommitIntegration(t.Context(), "productize: rebuild shared memory")
	if err != nil {
		t.Fatalf("CommitIntegration() error = %v", err)
	}
	if !committed.Changed || committed.Commit == integration.HEAD {
		t.Fatalf("CommitIntegration() = %#v", committed)
	}
	if err := lifecycle.RequireIntegrationClean(t.Context()); err != nil {
		t.Fatalf("RequireIntegrationClean(clean) error = %v", err)
	}
	current, err := lifecycle.CommitIntegration(t.Context(), "unused message")
	if err != nil {
		t.Fatalf("CommitIntegration(clean) error = %v", err)
	}
	if current.Changed || current.Commit != committed.Commit {
		t.Fatalf("CommitIntegration(clean) = %#v, want current commit %s", current, committed.Commit)
	}
	task, err := lifecycle.CreateTask(t.Context(), "task_01")
	if err != nil {
		t.Fatalf("CreateTask() error = %v", err)
	}
	if task.HEAD != committed.Commit {
		t.Fatalf("task base HEAD = %s, want integration HEAD %s", task.HEAD, committed.Commit)
	}
}

func TestMergeConflictIsReportedAndAbortedCleanly(t *testing.T) {
	repo := initRepository(t)
	lifecycle := preflightTestLifecycle(t, repo, []string{"task_01", "task_02"})
	if _, err := lifecycle.CreateIntegration(t.Context()); err != nil {
		t.Fatalf("CreateIntegration() error = %v", err)
	}
	for _, taskID := range []string{"task_01", "task_02"} {
		checkout, err := lifecycle.CreateTask(t.Context(), taskID)
		if err != nil {
			t.Fatalf("CreateTask(%s) error = %v", taskID, err)
		}
		writeFile(t, filepath.Join(checkout.WorktreePath, "README.md"), taskID+"\n")
		if _, err := lifecycle.CommitTask(t.Context(), taskID, "feat: "+taskID); err != nil {
			t.Fatalf("CommitTask(%s) error = %v", taskID, err)
		}
	}

	merged, err := lifecycle.MergeTasks(t.Context(), []string{"task_02", "task_01"})
	if !errors.Is(err, ErrMergeConflict) {
		t.Fatalf("MergeTasks() error = %v, want ErrMergeConflict", err)
	}
	if got, want := mergeTaskIDs(merged), []string{"task_01"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("merged tasks = %v, want %v", got, want)
	}
	var conflict *MergeConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("MergeTasks() error type = %T, want *MergeConflictError", err)
	}
	if got, want := conflict.Paths, []string{"README.md"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("conflict paths = %v, want %v", got, want)
	}
	if status := runGit(t, lifecycle.Layout().IntegrationWorktree, "status", "--porcelain=v1"); status != "" {
		t.Fatalf("integration worktree remained dirty after abort: %q", status)
	}
	if _, statErr := os.Stat(lifecycle.Layout().Tasks[1].WorktreePath); statErr != nil {
		t.Fatalf("conflicted task worktree was not retained: %v", statErr)
	}
}

func TestFinalizeRefusesChangedOriginalCheckout(t *testing.T) {
	tests := []struct {
		name   string
		change func(*testing.T, string)
	}{
		{
			name: "dirty",
			change: func(t *testing.T, repo string) {
				t.Helper()
				writeFile(t, filepath.Join(repo, "user.txt"), "user change\n")
			},
		},
		{
			name: "new commit",
			change: func(t *testing.T, repo string) {
				t.Helper()
				writeFile(t, filepath.Join(repo, "user.txt"), "user commit\n")
				runGit(t, repo, "add", "--all")
				runGit(t, repo, "commit", "--no-gpg-sign", "-m", "user commit")
			},
		},
		{
			name: "different branch",
			change: func(t *testing.T, repo string) {
				t.Helper()
				runGit(t, repo, "switch", "-c", "user-branch")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := initRepository(t)
			lifecycle := lifecycleWithIntegratedTask(t, repo)
			integrationHEAD := strings.TrimSpace(runGit(t, lifecycle.Layout().IntegrationWorktree, "rev-parse", "HEAD"))
			tc.change(t, repo)

			_, err := lifecycle.Finalize(t.Context())
			if !errors.Is(err, ErrOriginalChanged) {
				t.Fatalf("Finalize() error = %v, want ErrOriginalChanged", err)
			}
			got := strings.TrimSpace(runGit(
				t,
				lifecycle.Layout().IntegrationWorktree,
				"rev-parse",
				"HEAD",
			))
			if got != integrationHEAD {
				t.Fatalf("integration HEAD changed: got %s, want %s", got, integrationHEAD)
			}
		})
	}
}

func TestFinalizeRefusesDirtyIntegrationCheckout(t *testing.T) {
	repo := initRepository(t)
	lifecycle := lifecycleWithIntegratedTask(t, repo)
	writeFile(t, filepath.Join(lifecycle.Layout().IntegrationWorktree, "verification-output.txt"), "dirty\n")

	_, err := lifecycle.Finalize(t.Context())
	if !errors.Is(err, ErrDirtyWorkspace) {
		t.Fatalf("Finalize() error = %v, want ErrDirtyWorkspace", err)
	}
	if got := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD")); got != lifecycle.StartState().HEAD {
		t.Fatalf("original HEAD = %s, want unchanged %s", got, lifecycle.StartState().HEAD)
	}
}

func TestCleanupRetainsFailedConflictedAndDirtyWorktrees(t *testing.T) {
	repo := initRepository(t)
	lifecycle := preflightTestLifecycle(t, repo, []string{"task_01", "task_02", "task_03"})
	if _, err := lifecycle.CreateIntegration(t.Context()); err != nil {
		t.Fatalf("CreateIntegration() error = %v", err)
	}
	for _, taskID := range []string{"task_01", "task_02", "task_03"} {
		if _, err := lifecycle.CreateTask(t.Context(), taskID); err != nil {
			t.Fatalf("CreateTask(%s) error = %v", taskID, err)
		}
	}
	dirtyTask := lifecycle.Layout().Tasks[2]
	writeFile(t, filepath.Join(dirtyTask.WorktreePath, "diagnostic.txt"), "retain me\n")

	result, err := lifecycle.Cleanup(t.Context(), map[string]TaskOutcome{
		"task_01": TaskFailed,
		"task_02": TaskConflicted,
		"task_03": TaskSucceeded,
	})
	if err == nil || !strings.Contains(err.Error(), "retain dirty worktree") {
		t.Fatalf("Cleanup() error = %v, want dirty retention error", err)
	}
	if len(result.Removed) != 0 || len(result.Retained) != 4 {
		t.Fatalf("Cleanup() = %#v", result)
	}
	for _, retained := range result.Retained {
		if _, statErr := os.Stat(retained); statErr != nil {
			t.Fatalf("retained path %q unavailable: %v", retained, statErr)
		}
	}
}

func TestCleanupDoesNotReportUncreatedPlannedWorktreesAsRetained(t *testing.T) {
	repo := initRepository(t)
	lifecycle := preflightTestLifecycle(t, repo, []string{"task_01", "task_02"})
	if _, err := lifecycle.CreateIntegration(t.Context()); err != nil {
		t.Fatalf("CreateIntegration() error = %v", err)
	}
	created, err := lifecycle.CreateTask(t.Context(), "task_01")
	if err != nil {
		t.Fatalf("CreateTask(task_01) error = %v", err)
	}

	result, err := lifecycle.Cleanup(t.Context(), map[string]TaskOutcome{
		"task_01": TaskFailed,
	})
	if err != nil {
		t.Fatalf("Cleanup() error = %v", err)
	}
	want := []string{created.WorktreePath, lifecycle.Layout().IntegrationWorktree}
	for index := range want {
		want[index], err = canonicalProspectivePath(want[index])
		if err != nil {
			t.Fatalf("canonicalProspectivePath() error = %v", err)
		}
	}
	sort.Strings(want)
	if !reflect.DeepEqual(result.Retained, want) {
		t.Fatalf("retained = %v, want %v", result.Retained, want)
	}
	if len(result.Removed) != 0 {
		t.Fatalf("removed = %v, want none", result.Removed)
	}
}

func lifecycleWithIntegratedTask(t *testing.T, repo string) *Lifecycle {
	t.Helper()
	lifecycle := preflightTestLifecycle(t, repo, []string{"task_01"})
	if _, err := lifecycle.CreateIntegration(t.Context()); err != nil {
		t.Fatalf("CreateIntegration() error = %v", err)
	}
	task, err := lifecycle.CreateTask(t.Context(), "task_01")
	if err != nil {
		t.Fatalf("CreateTask() error = %v", err)
	}
	writeFile(t, filepath.Join(task.WorktreePath, "task.txt"), "task change\n")
	if _, err := lifecycle.CommitTask(t.Context(), "task_01", "feat: task"); err != nil {
		t.Fatalf("CommitTask() error = %v", err)
	}
	if _, err := lifecycle.MergeTasks(t.Context(), []string{"task_01"}); err != nil {
		t.Fatalf("MergeTasks() error = %v", err)
	}
	return lifecycle
}

func preflightTestLifecycle(t *testing.T, repo string, taskIDs []string) *Lifecycle {
	t.Helper()
	lifecycle, err := Preflight(t.Context(), Options{
		WorkspaceRoot: repo,
		WorktreesRoot: filepath.Join(t.TempDir(), "worktrees"),
		RunID:         "run-1",
		TaskIDs:       taskIDs,
	})
	if err != nil {
		t.Fatalf("Preflight() error = %v", err)
	}
	return lifecycle
}

func initRepository(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}
	repo := t.TempDir()
	runGit(t, repo, "init", "-q", "-b", "main")
	runGit(t, repo, "config", "user.email", "taskworktree@example.com")
	runGit(t, repo, "config", "user.name", "Task Worktree Test")
	runGit(t, repo, "config", "commit.gpgsign", "false")
	writeFile(t, filepath.Join(repo, "README.md"), "initial\n")
	runGit(t, repo, "add", "README.md")
	runGit(t, repo, "commit", "--no-gpg-sign", "-m", "initial")
	return repo
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_DATE=2026-01-01T00:00:00Z",
		"GIT_COMMITTER_DATE=2026-01-01T00:00:00Z",
		"GIT_TERMINAL_PROMPT=0",
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, output)
	}
	return string(output)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile(%q): %v", path, err)
	}
}

func assertFileContent(t *testing.T, path, want string) {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", path, err)
	}
	if string(content) != want {
		t.Fatalf("content of %q = %q, want %q", path, content, want)
	}
}

func taskIDs(tasks []TaskLayout) []string {
	result := make([]string, 0, len(tasks))
	for _, task := range tasks {
		result = append(result, task.TaskID)
	}
	return result
}

func mergeTaskIDs(tasks []MergeResult) []string {
	result := make([]string, 0, len(tasks))
	for _, task := range tasks {
		result = append(result, task.TaskID)
	}
	return result
}
