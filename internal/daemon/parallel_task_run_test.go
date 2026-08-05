package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	apicore "github.com/itseffi/productize/internal/api/core"
	"github.com/itseffi/productize/internal/core/model"
	taskworktree "github.com/itseffi/productize/internal/core/run"
	"github.com/itseffi/productize/internal/store/globaldb"
	eventspkg "github.com/itseffi/productize/pkg/productize/events"
)

func TestRunManagerParallelTasksUsesWaveBarrierAndFinalizes(t *testing.T) {
	started := make(chan string, 2)
	release := make(chan struct{})
	var running atomic.Int32
	var maximum atomic.Int32
	env := newRunManagerTestEnv(t, runManagerTestDeps{
		prepare: func(
			_ context.Context,
			cfg *model.RuntimeConfig,
			scope model.RunScope,
		) (*model.SolvePreparation, error) {
			return &model.SolvePreparation{
				Jobs:         []model.Job{{CodeFiles: append([]string(nil), cfg.TaskIDs...)}},
				RunArtifacts: scope.RunArtifacts(),
			}, nil
		},
		execute: func(ctx context.Context, _ *model.SolvePreparation, cfg *model.RuntimeConfig) error {
			if _, err := os.Stat(filepath.Join(cfg.TasksDir, "memory", "MEMORY.md")); err != nil {
				return fmt.Errorf("shared workflow memory was not initialized before child execution: %w", err)
			}
			current := running.Add(1)
			defer running.Add(-1)
			for {
				prior := maximum.Load()
				if current <= prior || maximum.CompareAndSwap(prior, current) {
					break
				}
			}
			taskID := cfg.TaskIDs[0]
			started <- taskID
			select {
			case <-release:
			case <-ctx.Done():
				return context.Cause(ctx)
			}
			taskPath := filepath.Join(cfg.TasksDir, taskID+".md")
			content, err := os.ReadFile(taskPath)
			if err != nil {
				return err
			}
			completed := strings.Replace(string(content), "status: pending", "status: completed", 1)
			if err := os.WriteFile(taskPath, []byte(completed), 0o600); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(cfg.WorkspaceRoot, taskID+".txt"), []byte(taskID+"\n"), 0o600)
		},
	})

	initializeParallelDaemonWorkspace(t, env)

	run := env.startTaskRun(
		t,
		"parallel-parent",
		rawJSON(t, `{"run_id":"parallel-parent","concurrent":2,"verification_command":"true"}`),
	)
	waitCtx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	seen := make(map[string]struct{}, 2)
	for len(seen) < 2 {
		select {
		case taskID := <-started:
			seen[taskID] = struct{}{}
		case <-waitCtx.Done():
			row, rowErr := env.globalDB.GetRun(t.Context(), run.RunID)
			status := runGitOutput(t, env.workspaceRoot, "status", "--porcelain")
			t.Fatalf(
				"wait for concurrent task starts: %v; run=%#v; load=%v; git status=%q",
				waitCtx.Err(),
				row,
				rowErr,
				status,
			)
		}
	}
	close(release)
	row := waitForRun(t, env.globalDB, run.RunID, func(row globaldb.Run) bool {
		return row.Status == runStatusCompleted || row.Status == runStatusFailed
	})
	if row.Status != runStatusCompleted {
		t.Fatalf("parallel run status = %q, error = %q", row.Status, row.ErrorText)
	}
	if maximum.Load() != 2 {
		t.Fatalf("maximum concurrent task executions = %d, want 2", maximum.Load())
	}
	for _, taskID := range []string{"task_01", "task_02"} {
		if _, err := os.Stat(filepath.Join(env.workspaceRoot, taskID+".txt")); err != nil {
			t.Fatalf("finalized task output %s: %v", taskID, err)
		}
	}
	artifacts, err := model.ResolveHomeRunArtifacts(run.RunID)
	if err != nil {
		t.Fatalf("ResolveHomeRunArtifacts() error = %v", err)
	}
	payload, err := os.ReadFile(filepath.Join(artifacts.RunDir, parallelTaskManifestName))
	if err != nil {
		t.Fatalf("read parallel manifest: %v", err)
	}
	var manifest parallelTaskManifest
	if err := json.Unmarshal(payload, &manifest); err != nil {
		t.Fatalf("decode parallel manifest: %v", err)
	}
	if !manifest.Finalized || len(manifest.Verifications) != 2 {
		t.Fatalf("parallel manifest = %#v", manifest)
	}
	events, err := env.manager.Events(t.Context(), run.RunID, apicore.RunEventPageQuery{})
	if err != nil {
		t.Fatalf("list run events: %v", err)
	}
	foundCheckpoint := false
	for _, event := range events.Events {
		if event.Kind == eventspkg.EventKindTaskSchedulerUpdated {
			foundCheckpoint = true
			break
		}
	}
	if !foundCheckpoint {
		t.Fatal("parallel run events did not contain task.scheduler_updated")
	}
}

func TestRunManagerParallelRerunSkipsPreviouslyIntegratedTasks(t *testing.T) {
	var failSecond atomic.Bool
	failSecond.Store(true)
	var firstCalls atomic.Int32
	var secondCalls atomic.Int32
	env := newRunManagerTestEnv(t, runManagerTestDeps{
		prepare: func(
			_ context.Context,
			cfg *model.RuntimeConfig,
			scope model.RunScope,
		) (*model.SolvePreparation, error) {
			return &model.SolvePreparation{
				Jobs:         []model.Job{{CodeFiles: append([]string(nil), cfg.TaskIDs...)}},
				RunArtifacts: scope.RunArtifacts(),
			}, nil
		},
		execute: func(_ context.Context, _ *model.SolvePreparation, cfg *model.RuntimeConfig) error {
			taskID := cfg.TaskIDs[0]
			if taskID == "task_01" {
				firstCalls.Add(1)
			} else {
				secondCalls.Add(1)
				if failSecond.Load() {
					return errors.New("task_02 failed intentionally")
				}
			}
			taskPath := filepath.Join(cfg.TasksDir, taskID+".md")
			content, err := os.ReadFile(taskPath)
			if err != nil {
				return err
			}
			completed := strings.Replace(string(content), "status: pending", "status: completed", 1)
			if err := os.WriteFile(taskPath, []byte(completed), 0o600); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(cfg.WorkspaceRoot, taskID+".txt"), []byte(taskID+"\n"), 0o600)
		},
	})
	initializeParallelDaemonWorkspace(t, env)

	first := env.startTaskRun(
		t,
		"parallel-partial",
		rawJSON(t, `{"run_id":"parallel-partial","concurrent":2,"verification_command":"true"}`),
	)
	firstRow := waitForRun(t, env.globalDB, first.RunID, func(row globaldb.Run) bool {
		return row.Status == runStatusCompleted || row.Status == runStatusFailed
	})
	if firstRow.Status != runStatusFailed {
		t.Fatalf("first run status = %q, want failed", firstRow.Status)
	}
	if _, err := os.Stat(filepath.Join(env.workspaceRoot, "task_01.txt")); err != nil {
		t.Fatalf("successful partial task was not finalized: %v", err)
	}
	if _, err := os.Stat(filepath.Join(env.workspaceRoot, "task_02.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed task output exists or stat failed unexpectedly: %v", err)
	}
	if status := runGitOutput(t, env.workspaceRoot, "status", "--porcelain"); status != "" {
		t.Fatalf("partial finalization left the original checkout dirty: %q", status)
	}

	failSecond.Store(false)
	second := env.startTaskRun(
		t,
		"parallel-rerun",
		rawJSON(t, `{"run_id":"parallel-rerun","concurrent":2,"verification_command":"true"}`),
	)
	secondRow := waitForRun(t, env.globalDB, second.RunID, func(row globaldb.Run) bool {
		return row.Status == runStatusCompleted || row.Status == runStatusFailed
	})
	if secondRow.Status != runStatusCompleted {
		t.Fatalf("rerun status = %q, error = %q", secondRow.Status, secondRow.ErrorText)
	}
	if firstCalls.Load() != 1 || secondCalls.Load() != 2 {
		t.Fatalf(
			"task call counts = task_01:%d task_02:%d, want 1 and 2",
			firstCalls.Load(),
			secondCalls.Load(),
		)
	}
}

func TestRunManagerParallelFailureWithoutMergeDoesNotAdvanceOriginal(t *testing.T) {
	env := newRunManagerTestEnv(t, runManagerTestDeps{
		prepare: func(
			_ context.Context,
			cfg *model.RuntimeConfig,
			scope model.RunScope,
		) (*model.SolvePreparation, error) {
			return &model.SolvePreparation{
				Jobs:         []model.Job{{CodeFiles: append([]string(nil), cfg.TaskIDs...)}},
				RunArtifacts: scope.RunArtifacts(),
			}, nil
		},
		execute: func(context.Context, *model.SolvePreparation, *model.RuntimeConfig) error {
			return errors.New("task failed intentionally")
		},
	})
	initializeParallelDaemonWorkspace(t, env)
	startingHEAD := runGitOutput(t, env.workspaceRoot, "rev-parse", "HEAD")

	run := env.startTaskRun(
		t,
		"parallel-no-progress",
		rawJSON(t, `{"run_id":"parallel-no-progress","concurrent":2,"verification_command":"true"}`),
	)
	row := waitForRun(t, env.globalDB, run.RunID, func(row globaldb.Run) bool {
		return row.Status == runStatusCompleted || row.Status == runStatusFailed
	})
	if row.Status != runStatusFailed {
		t.Fatalf("parallel run status = %q, want failed", row.Status)
	}
	if currentHEAD := runGitOutput(t, env.workspaceRoot, "rev-parse", "HEAD"); currentHEAD != startingHEAD {
		t.Fatalf("original HEAD changed from %s to %s without a merged task", startingHEAD, currentHEAD)
	}
	sharedMemoryPath := filepath.Join(
		env.workspaceRoot,
		".productize",
		"tasks",
		env.workflowSlug,
		"memory",
		"MEMORY.md",
	)
	if _, err := os.Stat(sharedMemoryPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("bootstrap-only shared memory reached original checkout: %v", err)
	}
}

func TestRunParallelIntegrationVerificationEnforcesCommandAndImmutableHEAD(t *testing.T) {
	tests := []struct {
		name         string
		command      string
		wantExitCode int
		wantError    string
	}{
		{name: "success", command: "printf verified", wantExitCode: 0},
		{name: "failed command", command: "printf failed >&2; exit 7", wantExitCode: 7, wantError: "failed"},
		{name: "dirty checkout", command: "printf dirty > verifier.tmp", wantExitCode: 0, wantError: "modified"},
		{
			name:         "committed mutation",
			command:      "printf mutation > verifier.tmp; git add verifier.tmp; git commit -m verifier",
			wantExitCode: 0,
			wantError:    "changed HEAD",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			active, lifecycle := parallelVerificationFixture(t)
			record, err := runParallelIntegrationVerification(
				active,
				&model.RuntimeConfig{VerificationCommand: tt.command},
				lifecycle,
				"verify-wave-001",
			)
			if tt.wantError == "" {
				if err != nil {
					t.Fatalf("runParallelIntegrationVerification() error = %v", err)
				}
				if record.Status != "passed" {
					t.Fatalf("verification status = %q, want passed", record.Status)
				}
			} else if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("verification error = %v, want substring %q", err, tt.wantError)
			}
			if record.ExitCode != tt.wantExitCode {
				t.Fatalf("exit code = %d, want %d", record.ExitCode, tt.wantExitCode)
			}
			for _, path := range []string{record.StdoutPath, record.StderrPath} {
				if _, statErr := os.Stat(path); statErr != nil {
					t.Fatalf("verification log %q: %v", path, statErr)
				}
			}
		})
	}
}

func TestResolveParallelVerificationCommand(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		configured string
		files      map[string]string
		want       string
		wantError  bool
	}{
		{name: "configured", configured: "npm run check", want: "npm run check"},
		{name: "make verify", files: map[string]string{"Makefile": "verify:\n\ttrue\n"}, want: "make verify"},
		{
			name: "pnpm verify script",
			files: map[string]string{
				"package.json":   `{"scripts":{"verify":"vitest run"}}`,
				"pnpm-lock.yaml": "lockfileVersion: '9.0'\n",
			},
			want: "pnpm run verify",
		},
		{name: "go module", files: map[string]string{"go.mod": "module example.com/test\n"}, want: "go test ./..."},
		{
			name:  "rust workspace",
			files: map[string]string{"Cargo.toml": "[workspace]\n"},
			want:  "cargo test --workspace",
		},
		{name: "missing", wantError: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			for name, content := range tt.files {
				if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
					t.Fatalf("write %s: %v", name, err)
				}
			}
			got, err := resolveParallelVerificationCommand(root, tt.configured)
			if tt.wantError {
				if err == nil {
					t.Fatal("expected missing verification command error")
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("resolve command = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestPrepareParallelTaskCoordinatorRejectsSharedAdditionalDirectories(t *testing.T) {
	t.Parallel()

	artifacts := model.RunArtifacts{RunID: "parallel-add-dir", RunDir: t.TempDir()}
	active := &activeRun{
		runID: "parallel-add-dir",
		ctx:   t.Context(),
		scope: &model.BaseRunScope{Artifacts: artifacts},
	}
	manager := &RunManager{}
	row := globaldb.Run{RunID: active.runID}
	cfg := &model.RuntimeConfig{
		Concurrent: 2,
		TasksDir:   t.TempDir(),
		AddDirs:    []string{"../shared"},
	}
	if err := os.WriteFile(
		filepath.Join(cfg.TasksDir, "task_01.md"),
		[]byte(parallelDaemonTask("task_01", nil)),
		0o600,
	); err != nil {
		t.Fatalf("write task: %v", err)
	}

	_, terminal := manager.prepareParallelTaskCoordinator(active, &row, cfg)
	if terminal == nil || !strings.Contains(terminal.errorText, "do not support add_dirs") {
		t.Fatalf("parallel add-dir terminal = %#v", terminal)
	}
}

func parallelVerificationFixture(t *testing.T) (*activeRun, *taskworktree.Lifecycle) {
	t.Helper()
	repo := t.TempDir()
	runGitOutput(t, repo, "init", "-q", "-b", "main")
	runGitOutput(t, repo, "config", "user.email", "parallel@example.com")
	runGitOutput(t, repo, "config", "user.name", "Parallel Test")
	runGitOutput(t, repo, "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("initial\n"), 0o600); err != nil {
		t.Fatalf("write README: %v", err)
	}
	runGitOutput(t, repo, "add", "README.md")
	runGitOutput(t, repo, "commit", "--no-gpg-sign", "-m", "initial")
	lifecycle, err := taskworktree.Preflight(t.Context(), taskworktree.Options{
		WorkspaceRoot: repo,
		WorktreesRoot: filepath.Join(t.TempDir(), "worktrees"),
		RunID:         "parallel-test",
		TaskIDs:       []string{"task_01"},
	})
	if err != nil {
		t.Fatalf("Preflight() error = %v", err)
	}
	if _, err := lifecycle.CreateIntegration(t.Context()); err != nil {
		t.Fatalf("CreateIntegration() error = %v", err)
	}
	artifacts := model.RunArtifacts{RunID: "parallel-test", RunDir: t.TempDir()}
	active := &activeRun{
		runID: "parallel-test",
		ctx:   t.Context(),
		scope: &model.BaseRunScope{Artifacts: artifacts},
	}
	return active, lifecycle
}

func TestMakefileHasVerifyTarget(t *testing.T) {
	t.Parallel()
	if !makefileHasVerifyTarget(".PHONY: verify\nverify: test\n") {
		t.Fatal("expected verify target")
	}
	if makefileHasVerifyTarget("verify-docs:\n") {
		t.Fatal("did not expect verify-docs target to match")
	}
}

func TestParallelTaskFailuresSortsTaskIDs(t *testing.T) {
	t.Parallel()
	err := parallelTaskFailures(map[string]error{
		"task_10": errors.New("ten"),
		"task_02": errors.New("two"),
	})
	if got := err.Error(); strings.Index(got, "task_02") > strings.Index(got, "task_10") {
		t.Fatalf("failure order is not stable: %s", got)
	}
}

func parallelDaemonTask(taskID string, dependencies []string) string {
	lines := []string{
		"---",
		"status: pending",
		"title: " + taskID,
		"type: backend",
		"complexity: low",
		"dependencies:",
	}
	if len(dependencies) == 0 {
		lines[len(lines)-1] = "dependencies: []"
	} else {
		for _, dependency := range dependencies {
			lines = append(lines, "  - "+dependency)
		}
	}
	lines = append(lines, "---", "", "# "+taskID, "")
	return strings.Join(lines, "\n")
}

func initializeParallelDaemonWorkspace(t *testing.T, env *runManagerTestEnv) {
	t.Helper()
	for _, taskID := range []string{"task_01", "task_02"} {
		env.writeWorkflowFile(t, env.workflowSlug, taskID+".md", parallelDaemonTask(taskID, nil))
	}
	runGitOutput(t, env.workspaceRoot, "init", "-q", "-b", "main")
	runGitOutput(t, env.workspaceRoot, "config", "user.email", "parallel-daemon@example.com")
	runGitOutput(t, env.workspaceRoot, "config", "user.name", "Parallel Daemon Test")
	runGitOutput(t, env.workspaceRoot, "config", "commit.gpgsign", "false")
	runGitOutput(t, env.workspaceRoot, "add", ".productize")
	runGitOutput(t, env.workspaceRoot, "commit", "--no-gpg-sign", "-m", "tasks")
}
