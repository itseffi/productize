package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/itseffi/productize/internal/core/model"
	toml "github.com/pelletier/go-toml/v2"
)

// ProjectRootReason identifies the evidence used to select a project root.
type ProjectRootReason string

const (
	ProjectRootReasonExplicitPath     ProjectRootReason = "explicit_path"
	ProjectRootReasonProductize       ProjectRootReason = "productize"
	ProjectRootReasonGit              ProjectRootReason = "git"
	ProjectRootReasonWorkspaceMarker  ProjectRootReason = "workspace_marker"
	ProjectRootReasonManifest         ProjectRootReason = "manifest"
	ProjectRootReasonCurrentDirectory ProjectRootReason = "current_directory"
)

// ProjectRootResolution describes the canonical root and the evidence that selected it.
type ProjectRootResolution struct {
	Root   string            `json:"root"`
	Marker string            `json:"marker"`
	Reason ProjectRootReason `json:"reason"`
}

type projectRootMarkerDetector func(string) (string, bool, error)
type projectRootWorkspaceDetector func(string) (bool, error)
type projectRootWorkspaceTable struct{}

// ResolveProjectRoot resolves a first-time project root without requiring an
// existing Productize workspace. An explicit path always wins; otherwise,
// marker categories are searched in precedence order.
func ResolveProjectRoot(ctx context.Context, explicitPath string) (ProjectRootResolution, error) {
	if err := context.Cause(ctx); err != nil {
		return ProjectRootResolution{}, fmt.Errorf("resolve project root: %w", err)
	}

	if explicitPath != "" {
		root, err := canonicalProjectRootDirectory(explicitPath)
		if err != nil {
			return ProjectRootResolution{}, fmt.Errorf("resolve explicit project root: %w", err)
		}
		return ProjectRootResolution{
			Root:   root,
			Marker: root,
			Reason: ProjectRootReasonExplicitPath,
		}, nil
	}

	currentDirectory, err := os.Getwd()
	if err != nil {
		return ProjectRootResolution{}, fmt.Errorf("get current directory: %w", err)
	}
	return discoverProjectRootFrom(ctx, currentDirectory)
}

func discoverProjectRootFrom(ctx context.Context, startDirectory string) (ProjectRootResolution, error) {
	start, err := canonicalProjectRootDirectory(startDirectory)
	if err != nil {
		return ProjectRootResolution{}, fmt.Errorf("resolve project root start directory: %w", err)
	}
	ancestors := projectRootAncestors(start)

	globalMarkerDirectory, hasGlobalMarker := discoverGlobalWorkspaceMarkerDir()
	productizeDetector := func(directory string) (string, bool, error) {
		candidate := filepath.Join(directory, model.WorkflowRootDirName)
		info, statErr := os.Stat(candidate)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				return "", false, nil
			}
			return "", false, fmt.Errorf("stat project marker %s: %w", candidate, statErr)
		}
		if !info.IsDir() {
			return "", false, nil
		}
		if hasGlobalMarker && sameWorkspaceMarkerDir(candidate, globalMarkerDirectory) {
			return "", false, nil
		}
		return model.WorkflowRootDirName, true, nil
	}

	searches := []struct {
		reason   ProjectRootReason
		detector projectRootMarkerDetector
	}{
		{reason: ProjectRootReasonProductize, detector: productizeDetector},
		{reason: ProjectRootReasonGit, detector: detectGitProjectRootMarker},
		{reason: ProjectRootReasonWorkspaceMarker, detector: detectWorkspaceProjectRootMarker},
		{reason: ProjectRootReasonManifest, detector: detectManifestProjectRootMarker},
	}
	for _, search := range searches {
		resolution, found, findErr := findNearestProjectRootMarker(ctx, ancestors, search.reason, search.detector)
		if findErr != nil {
			return ProjectRootResolution{}, findErr
		}
		if found {
			return resolution, nil
		}
	}

	return ProjectRootResolution{
		Root:   start,
		Marker: ".",
		Reason: ProjectRootReasonCurrentDirectory,
	}, nil
}

func canonicalProjectRootDirectory(path string) (string, error) {
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("make path absolute: %w", err)
	}
	resolvedPath, err := filepath.EvalSymlinks(absolutePath)
	if err != nil {
		return "", fmt.Errorf("resolve path symlinks: %w", err)
	}
	info, err := os.Stat(resolvedPath)
	if err != nil {
		return "", fmt.Errorf("stat path: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("path is not a directory: %s", resolvedPath)
	}
	return filepath.Clean(resolvedPath), nil
}

func projectRootAncestors(start string) []string {
	ancestors := make([]string, 0, 8)
	for current := start; ; current = filepath.Dir(current) {
		ancestors = append(ancestors, current)
		if parent := filepath.Dir(current); parent == current {
			return ancestors
		}
	}
}

func findNearestProjectRootMarker(
	ctx context.Context,
	ancestors []string,
	reason ProjectRootReason,
	detector projectRootMarkerDetector,
) (ProjectRootResolution, bool, error) {
	for _, directory := range ancestors {
		if err := context.Cause(ctx); err != nil {
			return ProjectRootResolution{}, false, fmt.Errorf("resolve project root: %w", err)
		}
		marker, found, err := detector(directory)
		if err != nil {
			return ProjectRootResolution{}, false, err
		}
		if found {
			return ProjectRootResolution{Root: directory, Marker: marker, Reason: reason}, true, nil
		}
	}
	return ProjectRootResolution{}, false, nil
}

func detectGitProjectRootMarker(directory string) (string, bool, error) {
	path := filepath.Join(directory, ".git")
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("stat project marker %s: %w", path, err)
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return "", false, nil
	}
	return ".git", true, nil
}

func detectWorkspaceProjectRootMarker(directory string) (string, bool, error) {
	for _, name := range []string{"go.work", "pnpm-workspace.yaml"} {
		found, err := projectRootRegularFileExists(filepath.Join(directory, name))
		if err != nil {
			return "", false, err
		}
		if found {
			return name, true, nil
		}
	}

	structuredMarkers := []struct {
		name     string
		marker   string
		detector projectRootWorkspaceDetector
	}{
		{name: "package.json", marker: "package.json#workspaces", detector: nodeManifestDefinesWorkspace},
		{name: "Cargo.toml", marker: "Cargo.toml#[workspace]", detector: cargoManifestDefinesWorkspace},
		{
			name:     "pyproject.toml",
			marker:   "pyproject.toml#[tool.uv.workspace]",
			detector: pythonManifestDefinesWorkspace,
		},
	}
	for _, candidate := range structuredMarkers {
		found, err := detectStructuredWorkspaceMarker(directory, candidate.name, candidate.detector)
		if err != nil {
			return "", false, err
		}
		if found {
			return candidate.marker, true, nil
		}
	}

	return "", false, nil
}

func detectStructuredWorkspaceMarker(
	directory string,
	name string,
	detector projectRootWorkspaceDetector,
) (bool, error) {
	path := filepath.Join(directory, name)
	found, err := projectRootRegularFileExists(path)
	if err != nil || !found {
		return false, err
	}
	return detector(path)
}

func detectManifestProjectRootMarker(directory string) (string, bool, error) {
	for _, name := range []string{"go.mod", "package.json", "Cargo.toml", "pyproject.toml"} {
		found, err := projectRootRegularFileExists(filepath.Join(directory, name))
		if err != nil {
			return "", false, err
		}
		if found {
			return name, true, nil
		}
	}
	return "", false, nil
}

func projectRootRegularFileExists(path string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("stat project marker %s: %w", path, err)
	}
	return info.Mode().IsRegular(), nil
}

func nodeManifestDefinesWorkspace(path string) (bool, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("read Node workspace marker %s: %w", path, err)
	}
	var manifest map[string]json.RawMessage
	if err := json.Unmarshal(content, &manifest); err != nil {
		return false, nil
	}
	workspaces, found := manifest["workspaces"]
	if !found {
		return false, nil
	}
	value := strings.TrimSpace(string(workspaces))
	if value == "" {
		return false, nil
	}
	return value[0] == '[' || value[0] == '{', nil
}

func cargoManifestDefinesWorkspace(path string) (bool, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("read Cargo workspace marker %s: %w", path, err)
	}
	var manifest struct {
		Workspace *projectRootWorkspaceTable `toml:"workspace"`
	}
	if err := toml.Unmarshal(content, &manifest); err != nil {
		return false, nil
	}
	return manifest.Workspace != nil, nil
}

func pythonManifestDefinesWorkspace(path string) (bool, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("read Python workspace marker %s: %w", path, err)
	}
	var manifest struct {
		Tool struct {
			UV struct {
				Workspace *projectRootWorkspaceTable `toml:"workspace"`
			} `toml:"uv"`
		} `toml:"tool"`
	}
	if err := toml.Unmarshal(content, &manifest); err != nil {
		return false, nil
	}
	return manifest.Tool.UV.Workspace != nil, nil
}
