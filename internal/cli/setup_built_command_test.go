package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestBuiltSetupTargetsOnlySelectedAgentDirectories(t *testing.T) {
	tests := []struct {
		name        string
		agents      []string
		wantRoots   []string
		forbidRoots []string
	}{
		{
			name:        "opencode only",
			agents:      []string{"opencode"},
			wantRoots:   []string{".agents/skills"},
			forbidRoots: []string{".claude/skills", ".factory/skills", ".opencode/skills"},
		},
		{
			name:        "codex only",
			agents:      []string{"codex"},
			wantRoots:   []string{".agents/skills"},
			forbidRoots: []string{".claude/skills", ".factory/skills", ".codex/skills"},
		},
		{
			name:        "claude only",
			agents:      []string{"claude-code"},
			wantRoots:   []string{".claude/skills"},
			forbidRoots: []string{".agents/skills", ".factory/skills"},
		},
		{
			name:        "repeated agents",
			agents:      []string{"codex", "claude-code"},
			wantRoots:   []string{".agents/skills", ".claude/skills"},
			forbidRoots: []string{".factory/skills", ".opencode/skills"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workspaceRoot := t.TempDir()
			homeDir := t.TempDir()
			args := []string{"setup", "--skill", "productize", "--copy", "--yes"}
			for _, agentName := range tt.agents {
				args = append(args, "--agent", agentName)
			}
			stdout, stderr, exitCode := runSetupCLICommand(t, workspaceRoot, homeDir, args...)
			if exitCode != 0 {
				t.Fatalf("setup exit=%d\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
			}
			for _, root := range tt.wantRoots {
				assertBuiltSetupSkill(t, workspaceRoot, root, "productize")
			}
			for _, root := range tt.forbidRoots {
				assertBuiltSetupPathMissing(t, filepath.Join(workspaceRoot, filepath.FromSlash(root)))
			}
			assertBuiltSetupFile(t, filepath.Join(workspaceRoot, ".productize", "catalog", "skills.json"))
			assertBuiltSetupFile(t, filepath.Join(workspaceRoot, ".productize", "catalog", "setup-ownership.json"))
			assertBuiltSetupOnlyAllowedRoots(t, workspaceRoot, append(tt.wantRoots, ".productize")...)
			if homePaths := walkBuiltSetupPaths(t, homeDir); len(homePaths) != 0 {
				t.Fatalf("project setup modified isolated home: %#v", homePaths)
			}
		})
	}
}

func TestBuiltSetupAllAgentsIsOnlyAllTargetShortcut(t *testing.T) {
	workspaceRoot := t.TempDir()
	homeDir := t.TempDir()
	stdout, stderr, exitCode := runSetupCLICommand(
		t,
		workspaceRoot,
		homeDir,
		"setup",
		"--skill",
		"productize",
		"--copy",
		"--all-agents",
		"--yes",
	)
	if exitCode != 0 {
		t.Fatalf("setup --all-agents exit=%d\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
	}
	for _, root := range []string{".agents/skills", ".claude/skills", ".factory/skills", ".pi/skills"} {
		assertBuiltSetupSkill(t, workspaceRoot, root, "productize")
	}
}

func TestBuiltSetupRejectsAmbiguousAgentFlagsBeforeMutation(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "comma-separated agents",
			args: []string{"setup", "--agent", "codex,claude-code", "--yes"},
			want: "one agent per occurrence",
		},
		{
			name: "agent and all agents",
			args: []string{"setup", "--agent", "codex", "--all-agents", "--yes"},
			want: "use only one of --agent or --all-agents",
		},
		{
			name: "onboarding comma-separated agents",
			args: []string{"onboard", "existing", "--agent", "codex,claude-code", "--yes", "--skip-register"},
			want: "one agent per occurrence",
		},
		{
			name: "onboarding agent and all agents",
			args: []string{"onboard", "existing", "--agent", "codex", "--all-agents", "--yes", "--skip-register"},
			want: "use only one of --agent or --all-agents",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workspaceRoot := t.TempDir()
			homeDir := t.TempDir()
			before := snapshotBuiltSetupState(t, workspaceRoot, homeDir)
			stdout, stderr, exitCode := runSetupCLICommand(t, workspaceRoot, homeDir, tt.args...)
			if exitCode != 1 {
				t.Fatalf("invalid setup exit=%d, want 1\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
			}
			if stdout != "" || !strings.Contains(stderr, tt.want) {
				t.Fatalf("unexpected invalid setup output\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
			}
			after := snapshotBuiltSetupState(t, workspaceRoot, homeDir)
			if !reflect.DeepEqual(after, before) {
				t.Fatalf("invalid setup mutated state\nbefore=%#v\nafter=%#v", before, after)
			}
		})
	}
}

func TestBuiltSetupCleanupJSONRemovesOnlyNonRetainedManagedTarget(t *testing.T) {
	workspaceRoot := t.TempDir()
	homeDir := t.TempDir()
	for _, agentName := range []string{"codex", "claude-code"} {
		stdout, stderr, exitCode := runSetupCLICommand(
			t,
			workspaceRoot,
			homeDir,
			"setup",
			"--agent",
			agentName,
			"--skill",
			"productize",
			"--copy",
			"--yes",
		)
		if exitCode != 0 {
			t.Fatalf("setup %s exit=%d\nstdout:\n%s\nstderr:\n%s", agentName, exitCode, stdout, stderr)
		}
	}

	stdout, stderr, exitCode := runSetupCLICommand(
		t,
		workspaceRoot,
		homeDir,
		"setup",
		"cleanup",
		"--keep-agent",
		"claude-code",
		"--yes",
		"--format",
		"json",
	)
	if exitCode != 0 {
		t.Fatalf("setup cleanup exit=%d\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
	}
	var result setupCleanupResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode setup cleanup JSON: %v\nstdout:\n%s", err, stdout)
	}
	if result.SchemaVersion != 1 || result.Status != setupCleanupStatusReady || result.Scope != "project" {
		t.Fatalf("unexpected cleanup result: %#v", result)
	}
	if !reflect.DeepEqual(result.KeepAgents, []string{"claude-code"}) || len(result.Removed) != 1 {
		t.Fatalf("unexpected cleanup selection/removal: %#v", result)
	}
	if result.Removed[0].Path != ".agents/skills/productize" {
		t.Fatalf("unexpected removed path: %#v", result.Removed)
	}
	assertBuiltSetupPathMissing(t, filepath.Join(workspaceRoot, ".agents", "skills", "productize"))
	assertBuiltSetupSkill(t, workspaceRoot, ".claude/skills", "productize")
}

func TestBuiltSetupCleanupDryRunIsPure(t *testing.T) {
	workspaceRoot := t.TempDir()
	homeDir := t.TempDir()
	stdout, stderr, exitCode := runSetupCLICommand(
		t,
		workspaceRoot,
		homeDir,
		"setup",
		"--agent",
		"codex",
		"--skill",
		"productize",
		"--copy",
		"--yes",
	)
	if exitCode != 0 {
		t.Fatalf("setup exit=%d\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
	}
	before := snapshotBuiltSetupState(t, workspaceRoot, homeDir)
	stdout, stderr, exitCode = runSetupCLICommand(
		t,
		workspaceRoot,
		homeDir,
		"setup",
		"cleanup",
		"--keep-agent",
		"claude-code",
		"--dry-run",
		"--format",
		"json",
	)
	if exitCode != 0 {
		t.Fatalf("cleanup dry-run exit=%d\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
	}
	var result setupCleanupResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode cleanup dry-run JSON: %v\nstdout:\n%s", err, stdout)
	}
	if !result.DryRun || len(result.RemovalCandidates) != 1 || len(result.Removed) != 0 {
		t.Fatalf("unexpected cleanup dry-run result: %#v", result)
	}
	after := snapshotBuiltSetupState(t, workspaceRoot, homeDir)
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("cleanup dry-run mutated state\nbefore=%#v\nafter=%#v", before, after)
	}
}

func TestBuiltSetupCleanupRejectsInvalidSelectionBeforeMutation(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "missing non-interactive retained agent",
			args: []string{"setup", "cleanup", "--dry-run"},
			want: "requires --keep-agent <name>",
		},
		{
			name: "comma-separated retained agents",
			args: []string{"setup", "cleanup", "--keep-agent", "codex,claude-code", "--dry-run"},
			want: "one agent per occurrence",
		},
		{
			name: "invalid format",
			args: []string{"setup", "cleanup", "--keep-agent", "codex", "--dry-run", "--format", "yaml"},
			want: "output format must be one of text or json",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workspaceRoot := t.TempDir()
			homeDir := t.TempDir()
			before := snapshotBuiltSetupState(t, workspaceRoot, homeDir)
			stdout, stderr, exitCode := runSetupCLICommand(t, workspaceRoot, homeDir, tt.args...)
			if exitCode != 1 {
				t.Fatalf("invalid cleanup exit=%d, want 1\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
			}
			if stdout != "" || !strings.Contains(stderr, tt.want) {
				t.Fatalf("unexpected invalid cleanup output\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
			}
			after := snapshotBuiltSetupState(t, workspaceRoot, homeDir)
			if !reflect.DeepEqual(after, before) {
				t.Fatalf("invalid cleanup mutated state\nbefore=%#v\nafter=%#v", before, after)
			}
		})
	}
}

func TestBuiltSetupCleanupPreservesDriftedManagedCopy(t *testing.T) {
	workspaceRoot := t.TempDir()
	homeDir := t.TempDir()
	stdout, stderr, exitCode := runSetupCLICommand(
		t,
		workspaceRoot,
		homeDir,
		"setup",
		"--agent",
		"codex",
		"--skill",
		"productize",
		"--copy",
		"--yes",
	)
	if exitCode != 0 {
		t.Fatalf("setup exit=%d\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
	}
	driftedPath := filepath.Join(workspaceRoot, ".agents", "skills", "productize", "SKILL.md")
	if err := os.WriteFile(driftedPath, []byte("user-owned drift\n"), 0o600); err != nil {
		t.Fatalf("drift managed skill: %v", err)
	}

	stdout, stderr, exitCode = runSetupCLICommand(
		t,
		workspaceRoot,
		homeDir,
		"setup",
		"cleanup",
		"--keep-agent",
		"claude-code",
		"--yes",
		"--format",
		"json",
	)
	if exitCode != 1 {
		t.Fatalf("cleanup drift exit=%d, want 1\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
	}
	if stderr != "" {
		t.Fatalf("JSON cleanup emitted human stderr: %s", stderr)
	}
	var result setupCleanupResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode drift cleanup JSON: %v\nstdout:\n%s", err, stdout)
	}
	if result.Status != setupCleanupStatusNeedsReview || len(result.Skipped) != 1 || len(result.Removed) != 0 {
		t.Fatalf("unexpected drift cleanup result: %#v", result)
	}
	contents, err := os.ReadFile(driftedPath)
	if err != nil {
		t.Fatalf("read preserved drift: %v", err)
	}
	if string(contents) != "user-owned drift\n" {
		t.Fatalf("drifted content changed: %q", contents)
	}
}

func TestBuiltTargetedSetupReportsOptionalCleanupCommand(t *testing.T) {
	workspaceRoot := t.TempDir()
	homeDir := t.TempDir()
	for _, agentName := range []string{"codex", "claude-code"} {
		stdout, stderr, exitCode := runSetupCLICommand(
			t,
			workspaceRoot,
			homeDir,
			"setup",
			"--agent",
			agentName,
			"--skill",
			"productize",
			"--copy",
			"--yes",
		)
		if exitCode != 0 {
			t.Fatalf("setup %s exit=%d\nstdout:\n%s\nstderr:\n%s", agentName, exitCode, stdout, stderr)
		}
		if agentName == "claude-code" {
			want := "productize setup cleanup --keep-agent claude-code --yes"
			if !strings.Contains(stdout, want) {
				t.Fatalf("targeted setup did not report cleanup command %q\nstdout:\n%s", want, stdout)
			}
		}
	}
}

type builtSetupSnapshot struct {
	Workspace []string
	Home      []string
}

func snapshotBuiltSetupState(t *testing.T, workspaceRoot, homeDir string) builtSetupSnapshot {
	t.Helper()
	return builtSetupSnapshot{
		Workspace: walkBuiltSetupPaths(t, workspaceRoot),
		Home:      walkBuiltSetupPaths(t, homeDir),
	}
}

func walkBuiltSetupPaths(t *testing.T, root string) []string {
	t.Helper()
	paths := []string{}
	err := filepath.WalkDir(root, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		paths = append(paths, filepath.ToSlash(relative))
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return paths
}

func runSetupCLICommand(
	t *testing.T,
	dir string,
	homeDir string,
	args ...string,
) (string, string, int) {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), validateTasksBinary(t), args...)
	cmd.Dir = dir
	cmd.Env = setupCLICommandEnv(homeDir)
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.String(), stderr.String(), 0
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("run setup command: %v", err)
	}
	return stdout.String(), stderr.String(), exitErr.ExitCode()
}

func setupCLICommandEnv(homeDir string) []string {
	values := map[string]string{
		"HOME":              homeDir,
		"CODEX_HOME":        filepath.Join(homeDir, ".codex"),
		"CLAUDE_CONFIG_DIR": filepath.Join(homeDir, ".claude"),
		"XDG_CONFIG_HOME":   filepath.Join(homeDir, ".config"),
	}
	env := make([]string, 0, len(os.Environ())+len(values))
	for _, entry := range os.Environ() {
		key, _, ok := strings.Cut(entry, "=")
		if ok {
			if _, replaced := values[key]; replaced {
				continue
			}
		}
		env = append(env, entry)
	}
	for key, value := range values {
		env = append(env, key+"="+value)
	}
	return env
}

func assertBuiltSetupSkill(t *testing.T, workspaceRoot, root, skill string) {
	t.Helper()
	assertBuiltSetupFile(t, filepath.Join(workspaceRoot, filepath.FromSlash(root), skill, "SKILL.md"))
}

func assertBuiltSetupFile(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("expected file %s: %v", path, err)
	}
	if info.IsDir() {
		t.Fatalf("expected file %s, got directory", path)
	}
}

func assertBuiltSetupPathMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be absent, got %v", path, err)
	}
}

func assertBuiltSetupOnlyAllowedRoots(t *testing.T, workspaceRoot string, allowedRoots ...string) {
	t.Helper()
	for _, path := range walkBuiltSetupPaths(t, workspaceRoot) {
		allowed := false
		for _, root := range allowedRoots {
			root = filepath.ToSlash(filepath.Clean(filepath.FromSlash(root)))
			if path == root || strings.HasPrefix(path, root+"/") || strings.HasPrefix(root, path+"/") {
				allowed = true
				break
			}
		}
		if !allowed {
			t.Fatalf("setup modified unselected directory %q; allowed roots: %#v", path, allowedRoots)
		}
	}
}
