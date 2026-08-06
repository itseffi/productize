package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestBuildParallelTaskDryRunPlanIsReadOnlyAndDeterministic(t *testing.T) {
	repo := t.TempDir()
	runParallelPlanGit(t, repo, "init", "-q", "-b", "main")
	runParallelPlanGit(t, repo, "config", "user.email", "parallel-plan@example.com")
	runParallelPlanGit(t, repo, "config", "user.name", "Parallel Plan Test")
	tasksDir := filepath.Join(repo, ".productize", "tasks", "demo")
	if err := os.MkdirAll(tasksDir, 0o755); err != nil {
		t.Fatalf("mkdir tasks: %v", err)
	}
	writeParallelPlanTask(t, tasksDir, "task_01.md", "pending", nil)
	writeParallelPlanTask(t, tasksDir, "task_02.md", "pending", nil)
	writeParallelPlanTask(t, tasksDir, "task_03.md", "pending", []string{"task_01", "task_02"})
	runParallelPlanGit(t, repo, "add", ".productize")
	runParallelPlanGit(t, repo, "commit", "--no-gpg-sign", "-m", "tasks")

	refsBefore := runParallelPlanGit(t, repo, "show-ref", "--heads")
	first, err := buildParallelTaskDryRunPlan(t.Context(), repo, tasksDir, "demo", 2, false, "make verify")
	if err != nil {
		t.Fatalf("buildParallelTaskDryRunPlan() error = %v", err)
	}
	second, err := buildParallelTaskDryRunPlan(t.Context(), repo, tasksDir, "demo", 2, false, "make verify")
	if err != nil {
		t.Fatalf("second buildParallelTaskDryRunPlan() error = %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("dry-run plans differ\nfirst:  %#v\nsecond: %#v", first, second)
	}
	if got, want := first.Waves, [][]string{{"task_01", "task_02"}, {"task_03"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("waves = %#v, want %#v", got, want)
	}
	if refsAfter := runParallelPlanGit(t, repo, "show-ref", "--heads"); refsAfter != refsBefore {
		t.Fatalf("dry-run changed refs\nbefore: %s\nafter: %s", refsBefore, refsAfter)
	}
	if status := runParallelPlanGit(t, repo, "status", "--porcelain"); status != "" {
		t.Fatalf("dry-run changed repository: %q", status)
	}

	var output bytes.Buffer
	if err := writeParallelTaskDryRunPlan(&output, "json", first); err != nil {
		t.Fatalf("write JSON plan: %v", err)
	}
	var decoded parallelTaskDryRunPlan
	if err := json.Unmarshal(output.Bytes(), &decoded); err != nil {
		t.Fatalf("decode JSON plan: %v", err)
	}
	if !reflect.DeepEqual(decoded, first) {
		t.Fatalf("decoded plan mismatch\nwant: %#v\ngot:  %#v", first, decoded)
	}
}

func writeParallelPlanTask(
	t *testing.T,
	tasksDir string,
	name string,
	status string,
	dependencies []string,
) {
	t.Helper()
	lines := []string{
		"---",
		"status: " + status,
		"title: " + name,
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
	lines = append(lines, "---", "", "# "+name, "")
	if err := os.WriteFile(filepath.Join(tasksDir, name), []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatalf("write task %s: %v", name, err)
	}
}

func runParallelPlanGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, output)
	}
	return string(output)
}
