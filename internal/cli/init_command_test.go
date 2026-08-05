package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	core "github.com/itseffi/productize/internal/core"
	"github.com/itseffi/productize/internal/core/model"
)

func TestInitExistingHelpShowsAdoptionFlags(t *testing.T) {
	t.Parallel()

	output, err := executeRootCommand("init", "existing", "--help")
	if err != nil {
		t.Fatalf("execute init existing help: %v", err)
	}
	for _, snippet := range []string{
		"productize init existing [path]",
		"--dry-run",
		"--exclude",
		"--force",
		"--format",
		".productize/project",
	} {
		if !strings.Contains(output, snippet) {
			t.Fatalf("expected help to include %q\noutput:\n%s", snippet, output)
		}
	}
}

func TestInitExistingWritesProjectKnowledgeForExplicitPath(t *testing.T) {
	t.Parallel()

	repositoryRoot := t.TempDir()
	root := filepath.Join(repositoryRoot, "services", "app")
	writeCLITestFile(t, repositoryRoot, ".git/HEAD", "ref: refs/heads/main\n")
	writeCLITestFile(t, root, "go.mod", "module example.com/app\n")
	writeCLITestFile(t, root, "Makefile", "verify:\n\tgo test ./...\n")

	output, err := executeRootCommand("init", "existing", root)
	if err != nil {
		t.Fatalf("execute init existing: %v\noutput:\n%s", err, output)
	}
	if !strings.Contains(output, "Project knowledge: .productize/project") {
		t.Fatalf("expected text output to mention project knowledge dir\n%s", output)
	}
	if !strings.Contains(output, "Promoted ADRs: 0") {
		t.Fatalf("expected text output to include promoted ADR count\n%s", output)
	}
	if !strings.Contains(output, "Root resolution: explicit_path (") {
		t.Fatalf("expected text output to include explicit root resolution\n%s", output)
	}
	for _, name := range []string{
		model.ProjectContextFileName,
		model.ProjectConventionsName,
		model.ProjectArchitectureName,
		model.ProjectDecisionsFileName,
		model.ProjectConstraintsName,
	} {
		path := filepath.Join(model.ProjectBaseDirForWorkspace(root), name)
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read generated project doc %s: %v", path, err)
		}
		if !strings.Contains(string(content), "productize:project-knowledge") {
			t.Fatalf("expected generated marker in %s", path)
		}
	}
}

func TestInitExistingEmitsJSONResult(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeCLITestFile(t, root, "go.mod", "module example.com/app\n")

	output, err := executeRootCommand("init", "existing", root, "--format", "json")
	if err != nil {
		t.Fatalf("execute init existing json: %v\noutput:\n%s", err, output)
	}
	var result core.ProjectAdoptionResult
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		t.Fatalf("decode json output: %v\n%s", err, output)
	}
	wantRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("canonicalize expected root: %v", err)
	}
	if result.WorkspaceRoot != wantRoot {
		t.Fatalf("WorkspaceRoot = %q, want %q", result.WorkspaceRoot, wantRoot)
	}
	if result.ProjectDir != ".productize/project" {
		t.Fatalf("ProjectDir = %q, want .productize/project", result.ProjectDir)
	}
	if len(result.Created) != 5 {
		t.Fatalf("Created count = %d, want 5", len(result.Created))
	}
}

func TestInitExistingDefaultsToDiscoveredWorkspaceRoot(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "internal", "feature")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatalf("mkdir nested dir: %v", err)
	}
	writeCLITestFile(t, root, ".git/HEAD", "ref: refs/heads/main\n")
	writeCLITestFile(t, root, "go.mod", "module example.com/app\n")

	originalWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(nested); err != nil {
		t.Fatalf("chdir nested: %v", err)
	}
	defer func() {
		_ = os.Chdir(originalWD)
	}()

	output, err := executeRootCommand("init", "existing", "--format", "json")
	if err != nil {
		t.Fatalf("execute init existing default root: %v\noutput:\n%s", err, output)
	}
	var result struct {
		core.ProjectAdoptionResult
		RootResolution struct {
			Root   string `json:"root"`
			Marker string `json:"marker"`
			Reason string `json:"reason"`
		} `json:"root_resolution"`
	}
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		t.Fatalf("decode json output: %v\n%s", err, output)
	}
	wantRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("eval root symlink: %v", err)
	}
	if result.WorkspaceRoot != wantRoot {
		t.Fatalf("WorkspaceRoot = %q, want %q", result.WorkspaceRoot, wantRoot)
	}
	if result.RootResolution.Root != wantRoot {
		t.Fatalf("root_resolution.root = %q, want %q", result.RootResolution.Root, wantRoot)
	}
	if result.RootResolution.Marker != ".git" {
		t.Fatalf("root_resolution.marker = %q, want .git", result.RootResolution.Marker)
	}
	if result.RootResolution.Reason != "git" {
		t.Fatalf("root_resolution.reason = %q, want git", result.RootResolution.Reason)
	}
}

func writeCLITestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
