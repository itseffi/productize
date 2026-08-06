package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestBuiltTasksRunParallelDryRunOutputFormatsAndPrecedence(t *testing.T) {
	tests := []struct {
		name                    string
		config                  string
		args                    []string
		wantJSON                bool
		wantConcurrent          int
		wantVerificationCommand string
	}{
		{
			name:                    "default text output",
			args:                    []string{"--concurrent", "2", "--verify-command", "make verify"},
			wantConcurrent:          2,
			wantVerificationCommand: "make verify",
		},
		{
			name: "explicit json output",
			args: []string{
				"--concurrent",
				"2",
				"--verify-command",
				"make verify",
				"--format",
				"json",
			},
			wantJSON:                true,
			wantConcurrent:          2,
			wantVerificationCommand: "make verify",
		},
		{
			name: "workspace json output",
			config: `
[tasks.run]
concurrent = 2
verify_command = "make workspace-verify"
output_format = "json"
`,
			wantJSON:                true,
			wantConcurrent:          2,
			wantVerificationCommand: "make workspace-verify",
		},
		{
			name: "explicit text overrides workspace json",
			config: `
[tasks.run]
concurrent = 2
verify_command = "make workspace-verify"
output_format = "json"
`,
			args:                    []string{"--format", "text"},
			wantConcurrent:          2,
			wantVerificationCommand: "make workspace-verify",
		},
		{
			name: "explicit runtime flags override workspace values",
			config: `
[tasks.run]
concurrent = 4
verify_command = "make workspace-verify"
output_format = "text"
`,
			args: []string{
				"--concurrent",
				"2",
				"--verify-command",
				"go test ./...",
				"--format",
				"json",
			},
			wantJSON:                true,
			wantConcurrent:          2,
			wantVerificationCommand: "go test ./...",
		},
		{
			name: "raw json emits the structured local plan",
			args: []string{
				"--concurrent",
				"2",
				"--verify-command",
				"make verify",
				"--format",
				"raw-json",
			},
			wantJSON:                true,
			wantConcurrent:          2,
			wantVerificationCommand: "make verify",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workspaceRoot, homeDir := makeBuiltTasksRunParallelFixture(t, tt.config)
			before := snapshotBuiltTasksRunDryPlanState(t, workspaceRoot, homeDir)

			args := []string{"tasks", "run", "demo", "--dry-run"}
			args = append(args, tt.args...)
			stdout, stderr, exitCode := runCLICommand(t, workspaceRoot, args...)
			if exitCode != 0 {
				t.Fatalf("tasks run exit=%d\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
			}

			if tt.wantJSON {
				var plan parallelTaskDryRunPlan
				if err := json.Unmarshal([]byte(stdout), &plan); err != nil {
					t.Fatalf("decode task plan: %v\nstdout:\n%s", err, stdout)
				}
				assertBuiltTaskRunPlan(t, plan, tt.wantConcurrent, tt.wantVerificationCommand)
				if strings.Contains(stdout, "parallel task plan:") {
					t.Fatalf("JSON output contains human-readable prefix: %q", stdout)
				}
			} else {
				if !strings.Contains(stdout, "parallel task plan: demo") ||
					!strings.Contains(stdout, "concurrent="+strconv.Itoa(tt.wantConcurrent)) ||
					!strings.Contains(stdout, "verification: "+tt.wantVerificationCommand) {
					t.Fatalf("unexpected text plan:\n%s", stdout)
				}
				var plan parallelTaskDryRunPlan
				if err := json.Unmarshal([]byte(stdout), &plan); err == nil {
					t.Fatalf("text output unexpectedly decoded as JSON: %#v", plan)
				}
			}

			after := snapshotBuiltTasksRunDryPlanState(t, workspaceRoot, homeDir)
			if !reflect.DeepEqual(after, before) {
				t.Fatalf("parallel dry-run mutated state\nbefore: %#v\nafter:  %#v", before, after)
			}
		})
	}
}

func TestBuiltTasksRunRejectsInvalidFormatsBeforeMutation(t *testing.T) {
	for _, format := range []string{"yaml", "JSON"} {
		t.Run(format, func(t *testing.T) {
			workspaceRoot, homeDir := makeBuiltTasksRunParallelFixture(t, "")
			before := snapshotBuiltTasksRunDryPlanState(t, workspaceRoot, homeDir)

			stdout, stderr, exitCode := runCLICommand(
				t,
				workspaceRoot,
				"tasks",
				"run",
				"demo",
				"--dry-run",
				"--concurrent",
				"2",
				"--format",
				format,
			)
			if exitCode != 1 {
				t.Fatalf("invalid format exit=%d, want 1\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
			}
			if stdout != "" || !strings.Contains(stderr, "invalid output format") {
				t.Fatalf("unexpected invalid-format output\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
			}

			after := snapshotBuiltTasksRunDryPlanState(t, workspaceRoot, homeDir)
			if !reflect.DeepEqual(after, before) {
				t.Fatalf("invalid format mutated state\nbefore: %#v\nafter:  %#v", before, after)
			}
		})
	}
}

func TestBuiltTasksRunRejectsInvalidParallelFlagsAndConfiguration(t *testing.T) {
	tests := []struct {
		name       string
		config     string
		args       []string
		wantExit   int
		wantStderr string
	}{
		{
			name:       "explicit zero concurrency",
			args:       []string{"--concurrent", "0"},
			wantExit:   1,
			wantStderr: "--concurrent must be greater than zero",
		},
		{
			name:       "explicit blank verification command",
			args:       []string{"--concurrent", "2", "--verify-command", "   "},
			wantExit:   1,
			wantStderr: "--verify-command cannot be blank",
		},
		{
			name: "configured zero concurrency",
			config: `
[tasks.run]
concurrent = 0
`,
			wantExit:   2,
			wantStderr: "tasks.run.concurrent must be greater than zero",
		},
		{
			name: "configured blank verification command",
			config: `
[tasks.run]
verify_command = "   "
`,
			wantExit:   2,
			wantStderr: "tasks.run.verify_command cannot be blank",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workspaceRoot, homeDir := makeBuiltTasksRunParallelFixture(t, tt.config)
			before := snapshotBuiltTasksRunDryPlanState(t, workspaceRoot, homeDir)

			args := []string{"tasks", "run", "demo", "--dry-run"}
			args = append(args, tt.args...)
			stdout, stderr, exitCode := runCLICommand(t, workspaceRoot, args...)
			if exitCode != tt.wantExit {
				t.Fatalf("tasks run exit=%d, want %d\nstdout:\n%s\nstderr:\n%s", exitCode, tt.wantExit, stdout, stderr)
			}
			if stdout != "" || !strings.Contains(stderr, tt.wantStderr) {
				t.Fatalf("unexpected validation output\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
			}

			after := snapshotBuiltTasksRunDryPlanState(t, workspaceRoot, homeDir)
			if !reflect.DeepEqual(after, before) {
				t.Fatalf("invalid input mutated state\nbefore: %#v\nafter:  %#v", before, after)
			}
		})
	}
}

type builtTasksRunDryPlanState struct {
	GitStatus      string
	GitRefs        string
	GitWorktrees   string
	HomeEntries    []string
	RunRootPresent bool
}

func makeBuiltTasksRunParallelFixture(t *testing.T, config string) (string, string) {
	t.Helper()

	workspaceRoot, tasksDir := makeValidateTasksWorkspace(t, "demo")
	writeRawTaskFileForCLI(t, tasksDir, "task_01.md", cliTaskMarkdown(
		[]string{
			"status: pending",
			"title: First Task",
			"type: backend",
			"complexity: low",
			"dependencies: []",
		},
		"# Task 1: First Task",
	))
	writeRawTaskFileForCLI(t, tasksDir, "task_02.md", cliTaskMarkdown(
		[]string{
			"status: pending",
			"title: Second Task",
			"type: backend",
			"complexity: low",
			"dependencies:",
			"  - task_01",
		},
		"# Task 2: Second Task",
	))
	writeCLIWorkspaceConfig(t, workspaceRoot, config)

	runParallelPlanGit(t, workspaceRoot, "init", "-q", "-b", "main")
	runParallelPlanGit(t, workspaceRoot, "config", "user.email", "tasks-run-built@example.com")
	runParallelPlanGit(t, workspaceRoot, "config", "user.name", "Tasks Run Built Test")
	runParallelPlanGit(t, workspaceRoot, "add", ".productize")
	runParallelPlanGit(t, workspaceRoot, "commit", "--no-gpg-sign", "-m", "fixture")

	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(homeDir, "xdg"))
	return workspaceRoot, homeDir
}

func snapshotBuiltTasksRunDryPlanState(
	t *testing.T,
	workspaceRoot string,
	homeDir string,
) builtTasksRunDryPlanState {
	t.Helper()

	return builtTasksRunDryPlanState{
		GitStatus:      runParallelPlanGit(t, workspaceRoot, "status", "--porcelain"),
		GitRefs:        runParallelPlanGit(t, workspaceRoot, "show-ref", "--heads"),
		GitWorktrees:   runParallelPlanGit(t, workspaceRoot, "worktree", "list", "--porcelain"),
		HomeEntries:    relativeDirectoryEntriesForCLITest(t, homeDir),
		RunRootPresent: pathExistsForCLITest(filepath.Join(workspaceRoot, ".productize", "runs")),
	}
}

func relativeDirectoryEntriesForCLITest(t *testing.T, root string) []string {
	t.Helper()

	entries := make([]string, 0)
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		kind := "file"
		if entry.IsDir() {
			kind = "dir"
		}
		entries = append(entries, filepath.ToSlash(relative)+":"+kind)
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot directory %s: %v", root, err)
	}
	sort.Strings(entries)
	return entries
}

func pathExistsForCLITest(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func assertBuiltTaskRunPlan(
	t *testing.T,
	plan parallelTaskDryRunPlan,
	wantConcurrent int,
	wantVerificationCommand string,
) {
	t.Helper()

	if plan.SchemaVersion != 1 || plan.Status != "planned" || !plan.DryRun {
		t.Fatalf("unexpected plan envelope: %#v", plan)
	}
	if plan.Workflow != "demo" || plan.Concurrent != wantConcurrent {
		t.Fatalf("unexpected plan target: %#v", plan)
	}
	if plan.VerificationCommand != wantVerificationCommand {
		t.Fatalf("verification command = %q, want %q", plan.VerificationCommand, wantVerificationCommand)
	}
	wantWaves := [][]string{{"task_01"}, {"task_02"}}
	if !reflect.DeepEqual(plan.Waves, wantWaves) {
		t.Fatalf("waves = %#v, want %#v", plan.Waves, wantWaves)
	}
	if len(plan.Tasks) != 2 || plan.Tasks[0].TaskID != "task_01" || plan.Tasks[1].TaskID != "task_02" {
		t.Fatalf("unexpected tasks: %#v", plan.Tasks)
	}
	if !reflect.DeepEqual(plan.Tasks[1].Dependencies, []string{"task_01"}) {
		t.Fatalf("task_02 dependencies = %#v", plan.Tasks[1].Dependencies)
	}
	if !reflect.DeepEqual(plan.MergeOrder, []string{"task_01", "task_02"}) {
		t.Fatalf("merge order = %#v", plan.MergeOrder)
	}
}
