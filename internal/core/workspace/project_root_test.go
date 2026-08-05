package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestResolveProjectRootUsesExplicitCanonicalPath(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	project := filepath.Join(root, "projects", "app")
	if err := os.MkdirAll(filepath.Join(project, "src"), 0o755); err != nil {
		t.Fatalf("create explicit project: %v", err)
	}
	writeProjectRootTestFile(t, root, ".git/HEAD", "ref: refs/heads/main\n")

	link := filepath.Join(t.TempDir(), "app-link")
	if err := os.Symlink(project, link); err != nil {
		t.Fatalf("create project symlink: %v", err)
	}

	resolution, err := ResolveProjectRoot(context.Background(), link)
	if err != nil {
		t.Fatalf("resolve explicit project root: %v", err)
	}
	canonicalProject, err := filepath.EvalSymlinks(project)
	if err != nil {
		t.Fatalf("canonicalize expected project: %v", err)
	}
	if resolution.Root != canonicalProject {
		t.Fatalf("Root = %q, want %q", resolution.Root, canonicalProject)
	}
	if resolution.Reason != ProjectRootReasonExplicitPath {
		t.Fatalf("Reason = %q, want %q", resolution.Reason, ProjectRootReasonExplicitPath)
	}
	if resolution.Marker != canonicalProject {
		t.Fatalf("Marker = %q, want %q", resolution.Marker, canonicalProject)
	}
}

func TestResolveProjectRootAppliesMarkerPrecedence(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		files      map[string]string
		start      string
		wantRoot   string
		wantReason ProjectRootReason
		wantMarker string
	}{
		{
			name: "productize marker outranks nearer git marker",
			files: map[string]string{
				".productize/config.toml": "",
				"nested/.git/HEAD":        "ref: refs/heads/main\n",
			},
			start:      "nested/pkg",
			wantRoot:   ".",
			wantReason: ProjectRootReasonProductize,
			wantMarker: ".productize",
		},
		{
			name: "nearest productize marker wins",
			files: map[string]string{
				".productize/config.toml":        "",
				"nested/.productize/config.toml": "",
			},
			start:      "nested/pkg",
			wantRoot:   "nested",
			wantReason: ProjectRootReasonProductize,
			wantMarker: ".productize",
		},
		{
			name: "git marker outranks nearer workspace marker",
			files: map[string]string{
				".git/HEAD":            "ref: refs/heads/main\n",
				"nested/go.work":       "go 1.24\n",
				"nested/app/go.mod":    "module example.com/app\n",
				"nested/app/main.go":   "package main\n",
				"nested/app/README.md": "# App\n",
			},
			start:      "nested/app",
			wantRoot:   ".",
			wantReason: ProjectRootReasonGit,
			wantMarker: ".git",
		},
		{
			name: "nearest git marker wins",
			files: map[string]string{
				".git/HEAD":        "ref: refs/heads/main\n",
				"nested/.git/HEAD": "ref: refs/heads/main\n",
			},
			start:      "nested/pkg",
			wantRoot:   "nested",
			wantReason: ProjectRootReasonGit,
			wantMarker: ".git",
		},
		{
			name: "workspace marker outranks nearer standalone manifest",
			files: map[string]string{
				"go.work":           "go 1.24\n",
				"nested/app/go.mod": "module example.com/app\n",
			},
			start:      "nested/app",
			wantRoot:   ".",
			wantReason: ProjectRootReasonWorkspaceMarker,
			wantMarker: "go.work",
		},
		{
			name: "nearest workspace marker wins",
			files: map[string]string{
				"go.work":                       "go 1.24\n",
				"nested/pnpm-workspace.yaml":    "packages:\n  - packages/*\n",
				"nested/packages/app/go.mod":    "module example.com/app\n",
				"nested/packages/app/README.md": "# App\n",
			},
			start:      "nested/packages/app",
			wantRoot:   "nested",
			wantReason: ProjectRootReasonWorkspaceMarker,
			wantMarker: "pnpm-workspace.yaml",
		},
		{
			name: "nearest standalone manifest wins",
			files: map[string]string{
				"go.mod":              "module example.com/root\n",
				"nested/package.json": `{ "name": "app" }`,
			},
			start:      "nested/src",
			wantRoot:   "nested",
			wantReason: ProjectRootReasonManifest,
			wantMarker: "package.json",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			for path, content := range tt.files {
				writeProjectRootTestFile(t, root, path, content)
			}
			start := filepath.Join(root, filepath.FromSlash(tt.start))
			if err := os.MkdirAll(start, 0o755); err != nil {
				t.Fatalf("create start directory: %v", err)
			}

			resolution, err := discoverProjectRootFrom(context.Background(), start)
			if err != nil {
				t.Fatalf("resolve project root: %v", err)
			}
			wantRoot, err := filepath.EvalSymlinks(filepath.Clean(filepath.Join(root, filepath.FromSlash(tt.wantRoot))))
			if err != nil {
				t.Fatalf("canonicalize expected root: %v", err)
			}
			if resolution.Root != wantRoot {
				t.Fatalf("Root = %q, want %q", resolution.Root, wantRoot)
			}
			if resolution.Reason != tt.wantReason {
				t.Fatalf("Reason = %q, want %q", resolution.Reason, tt.wantReason)
			}
			if resolution.Marker != tt.wantMarker {
				t.Fatalf("Marker = %q, want %q", resolution.Marker, tt.wantMarker)
			}
		})
	}
}

func TestResolveProjectRootRecognizesWorkspaceMarkers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		path       string
		content    string
		wantMarker string
	}{
		{name: "go workspace", path: "go.work", content: "go 1.24\n", wantMarker: "go.work"},
		{
			name:       "pnpm workspace",
			path:       "pnpm-workspace.yaml",
			content:    "packages:\n  - packages/*\n",
			wantMarker: "pnpm-workspace.yaml",
		},
		{
			name:       "node workspace",
			path:       "package.json",
			content:    `{ "private": true, "workspaces": ["packages/*"] }`,
			wantMarker: "package.json#workspaces",
		},
		{
			name:       "cargo workspace",
			path:       "Cargo.toml",
			content:    "[workspace]\nmembers = [\"crates/*\"]\n",
			wantMarker: "Cargo.toml#[workspace]",
		},
		{
			name:       "python uv workspace",
			path:       "pyproject.toml",
			content:    "[tool.uv.workspace]\nmembers = [\"packages/*\"]\n",
			wantMarker: "pyproject.toml#[tool.uv.workspace]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeProjectRootTestFile(t, root, tt.path, tt.content)
			start := filepath.Join(root, "packages", "app", "src")
			if err := os.MkdirAll(start, 0o755); err != nil {
				t.Fatalf("create start directory: %v", err)
			}

			resolution, err := discoverProjectRootFrom(context.Background(), start)
			if err != nil {
				t.Fatalf("resolve project root: %v", err)
			}
			wantRoot, err := filepath.EvalSymlinks(root)
			if err != nil {
				t.Fatalf("canonicalize expected root: %v", err)
			}
			if resolution.Root != wantRoot {
				t.Fatalf("Root = %q, want %q", resolution.Root, wantRoot)
			}
			if resolution.Reason != ProjectRootReasonWorkspaceMarker {
				t.Fatalf("Reason = %q, want %q", resolution.Reason, ProjectRootReasonWorkspaceMarker)
			}
			if resolution.Marker != tt.wantMarker {
				t.Fatalf("Marker = %q, want %q", resolution.Marker, tt.wantMarker)
			}
		})
	}
}

func TestResolveProjectRootRecognizesGitWorktreeFile(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeProjectRootTestFile(t, root, ".git", "gitdir: ../.git/worktrees/app\n")
	start := filepath.Join(root, "src")
	if err := os.MkdirAll(start, 0o755); err != nil {
		t.Fatalf("create start directory: %v", err)
	}

	resolution, err := discoverProjectRootFrom(context.Background(), start)
	if err != nil {
		t.Fatalf("resolve project root: %v", err)
	}
	wantRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("canonicalize expected root: %v", err)
	}
	if resolution.Root != wantRoot {
		t.Fatalf("Root = %q, want %q", resolution.Root, wantRoot)
	}
	if resolution.Reason != ProjectRootReasonGit {
		t.Fatalf("Reason = %q, want %q", resolution.Reason, ProjectRootReasonGit)
	}
}

func TestResolveProjectRootIgnoresGlobalProductizeDirectory(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "projects", "app")
	start := filepath.Join(project, "src")
	if err := os.MkdirAll(filepath.Join(root, ".productize"), 0o755); err != nil {
		t.Fatalf("create global productize directory: %v", err)
	}
	if err := os.MkdirAll(start, 0o755); err != nil {
		t.Fatalf("create project directory: %v", err)
	}
	writeProjectRootTestFile(t, project, "go.mod", "module example.com/app\n")

	originalUserHomeDir := osUserHomeDir
	osUserHomeDir = func() (string, error) { return root, nil }
	t.Cleanup(func() { osUserHomeDir = originalUserHomeDir })

	resolution, err := discoverProjectRootFrom(context.Background(), start)
	if err != nil {
		t.Fatalf("resolve project root: %v", err)
	}
	wantRoot, err := filepath.EvalSymlinks(project)
	if err != nil {
		t.Fatalf("canonicalize expected root: %v", err)
	}
	if resolution.Root != wantRoot {
		t.Fatalf("Root = %q, want %q", resolution.Root, wantRoot)
	}
	if resolution.Reason != ProjectRootReasonManifest {
		t.Fatalf("Reason = %q, want %q", resolution.Reason, ProjectRootReasonManifest)
	}
}

func TestResolveProjectRootFallsBackToCanonicalCurrentDirectory(t *testing.T) {
	root := t.TempDir()
	realStart := filepath.Join(root, "real")
	if err := os.MkdirAll(realStart, 0o755); err != nil {
		t.Fatalf("create real start directory: %v", err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(realStart, link); err != nil {
		t.Fatalf("create start symlink: %v", err)
	}

	originalWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("get current directory: %v", err)
	}
	if err := os.Chdir(link); err != nil {
		t.Fatalf("change current directory: %v", err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(originalWD); err != nil {
			t.Errorf("restore current directory: %v", err)
		}
	})

	resolution, err := ResolveProjectRoot(context.Background(), "")
	if err != nil {
		t.Fatalf("resolve project root: %v", err)
	}
	wantRoot, err := filepath.EvalSymlinks(realStart)
	if err != nil {
		t.Fatalf("canonicalize expected root: %v", err)
	}
	if resolution.Root != wantRoot {
		t.Fatalf("Root = %q, want %q", resolution.Root, wantRoot)
	}
	if resolution.Reason != ProjectRootReasonCurrentDirectory {
		t.Fatalf("Reason = %q, want %q", resolution.Reason, ProjectRootReasonCurrentDirectory)
	}
	if resolution.Marker != "." {
		t.Fatalf("Marker = %q, want current-directory marker", resolution.Marker)
	}
}

func TestResolveProjectRootRejectsMissingExplicitPath(t *testing.T) {
	t.Parallel()

	_, err := ResolveProjectRoot(context.Background(), filepath.Join(t.TempDir(), "missing"))
	if err == nil {
		t.Fatal("ResolveProjectRoot() error = nil, want missing explicit path error")
	}
}

func writeProjectRootTestFile(t *testing.T, root, relativePath, content string) {
	t.Helper()

	path := filepath.Join(root, filepath.FromSlash(relativePath))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create parent directory for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
