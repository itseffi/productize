package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/itseffi/productize/internal/core/model"
)

const projectKnowledgeMarker = "<!-- productize:project-knowledge v1 -->"

type projectScan struct {
	WorkspaceRoot       string
	Manifests           []string
	PackageManagers     []string
	BuildCommands       []string
	TestCommands        []string
	AgentInstructions   []string
	Documentation       []string
	TopLevelDirectories []string
	TopLevelFiles       []string
	ActiveWorkflows     []string
	ArchivedWorkflows   []string
	AcceptedADRs        []promotedADR
	WorkflowMemories    []promotedWorkflowMemory
	Warnings            []string
}

type promotedADR struct {
	SourcePath string
	Title      string
}

type promotedWorkflowMemory struct {
	Workflow string
	Path     string
	Sections []promotedMemorySection
}

type promotedMemorySection struct {
	Title string
	Lines []string
}

type generatedProjectDoc struct {
	Name    string
	Content string
}

// adoptExistingProject scans an existing repository and writes durable project
// knowledge docs under .productize/project.
func adoptExistingProject(ctx context.Context, cfg model.ProjectAdoptionConfig) (*model.ProjectAdoptionResult, error) {
	root, err := resolveProjectAdoptionRoot(cfg.WorkspaceRoot)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("adopt existing project: %w", err)
	}

	scan, err := scanExistingProject(ctx, root)
	if err != nil {
		return nil, err
	}

	docs := renderProjectDocs(scan)
	result := &model.ProjectAdoptionResult{
		WorkspaceRoot:       root,
		ProjectDir:          filepath.ToSlash(filepath.Join(model.WorkflowRootDirName, model.WorkflowProjectDirName)),
		Warnings:            append([]string(nil), scan.Warnings...),
		PromotedADRs:        len(scan.AcceptedADRs),
		PromotedMemoryItems: countPromotedMemoryItems(scan.WorkflowMemories),
	}
	if err := writeProjectDocs(ctx, root, docs, cfg, result); err != nil {
		return result, err
	}
	sort.Strings(result.Created)
	sort.Strings(result.Updated)
	sort.Strings(result.Skipped)
	sort.Strings(result.Warnings)
	return result, nil
}

func resolveProjectAdoptionRoot(workspaceRoot string) (string, error) {
	root := strings.TrimSpace(workspaceRoot)
	if root == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("get working directory: %w", err)
		}
		root = cwd
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolve project root: %w", err)
	}
	info, err := os.Stat(absRoot)
	if err != nil {
		return "", fmt.Errorf("stat project root: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("project root is not a directory: %s", absRoot)
	}
	return filepath.Clean(absRoot), nil
}

func scanExistingProject(ctx context.Context, root string) (projectScan, error) {
	scan := projectScan{WorkspaceRoot: root}
	entries, err := os.ReadDir(root)
	if err != nil {
		return scan, fmt.Errorf("read project root: %w", err)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return scan, fmt.Errorf("scan project root: %w", err)
		}
		name := entry.Name()
		if shouldIgnoreProjectPath(name, entry.IsDir()) {
			continue
		}
		if entry.IsDir() {
			scan.TopLevelDirectories = append(scan.TopLevelDirectories, name+"/")
			continue
		}
		scan.TopLevelFiles = append(scan.TopLevelFiles, name)
	}
	sort.Strings(scan.TopLevelDirectories)
	sort.Strings(scan.TopLevelFiles)

	scanKnownProjectFiles(root, &scan)
	scanMakefileCommands(root, &scan)
	scanPackageJSON(root, &scan)
	if err := scanAgentInstructions(ctx, root, &scan); err != nil {
		return scan, err
	}
	if err := scanWorkflowKnowledge(ctx, root, &scan); err != nil {
		return scan, err
	}
	sortProjectScan(&scan)
	return scan, nil
}

func shouldIgnoreProjectPath(name string, isDir bool) bool {
	switch name {
	case ".git", ".hg", ".svn", "node_modules", "vendor", "dist", "build", "target",
		".next", "out", "coverage", ".cache", ".turbo":
		return true
	}
	return isDir && strings.HasPrefix(name, ".") && name != model.WorkflowRootDirName && name != ".github"
}

func scanKnownProjectFiles(root string, scan *projectScan) {
	manifestCandidates := []string{
		"go.mod",
		"go.sum",
		"package.json",
		"pnpm-lock.yaml",
		"package-lock.json",
		"yarn.lock",
		"bun.lockb",
		"Cargo.toml",
		"pyproject.toml",
		"requirements.txt",
		"Makefile",
		"justfile",
		"Dockerfile",
		"docker-compose.yml",
		"tsconfig.json",
		"deno.json",
	}
	for _, candidate := range manifestCandidates {
		if regularFileExists(filepath.Join(root, candidate)) {
			scan.Manifests = append(scan.Manifests, candidate)
		}
	}

	switch {
	case regularFileExists(filepath.Join(root, "go.mod")):
		scan.PackageManagers = append(scan.PackageManagers, "go")
		scan.TestCommands = append(scan.TestCommands, "go test ./...")
	case regularFileExists(filepath.Join(root, "Cargo.toml")):
		scan.PackageManagers = append(scan.PackageManagers, "cargo")
		scan.BuildCommands = append(scan.BuildCommands, "cargo build")
		scan.TestCommands = append(scan.TestCommands, "cargo test")
	}
	switch {
	case regularFileExists(filepath.Join(root, "pnpm-lock.yaml")):
		scan.PackageManagers = append(scan.PackageManagers, "pnpm")
	case regularFileExists(filepath.Join(root, "yarn.lock")):
		scan.PackageManagers = append(scan.PackageManagers, "yarn")
	case regularFileExists(filepath.Join(root, "bun.lockb")):
		scan.PackageManagers = append(scan.PackageManagers, "bun")
	case regularFileExists(filepath.Join(root, "package-lock.json")),
		regularFileExists(filepath.Join(root, "package.json")):
		scan.PackageManagers = append(scan.PackageManagers, "npm")
	}

	docCandidates := []string{"README.md", "docs", "CONTRIBUTING.md", "CHANGELOG.md", "LICENSE"}
	for _, candidate := range docCandidates {
		if pathExists(filepath.Join(root, candidate)) {
			scan.Documentation = append(scan.Documentation, candidate)
		}
	}
}

func scanMakefileCommands(root string, scan *projectScan) {
	path := filepath.Join(root, "Makefile")
	content, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(content), "\n") {
		target, ok := parseMakeTarget(line)
		if !ok {
			continue
		}
		command := "make " + target
		switch target {
		case "build", "verify", "fmt", "lint":
			scan.BuildCommands = append(scan.BuildCommands, command)
		case "test":
			scan.TestCommands = append(scan.TestCommands, command)
		}
	}
}

func parseMakeTarget(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(line, "\t") {
		return "", false
	}
	idx := strings.Index(trimmed, ":")
	if idx <= 0 {
		return "", false
	}
	target := strings.TrimSpace(trimmed[:idx])
	if target == "" || strings.ContainsAny(target, " \t$") || strings.HasPrefix(target, ".") {
		return "", false
	}
	return target, true
}

func scanPackageJSON(root string, scan *projectScan) {
	path := filepath.Join(root, "package.json")
	content, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var parsed struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(content, &parsed); err != nil {
		scan.Warnings = append(scan.Warnings, "package.json could not be parsed")
		return
	}
	for _, name := range []string{"build", "typecheck", "lint", "format"} {
		if _, ok := parsed.Scripts[name]; ok {
			scan.BuildCommands = append(scan.BuildCommands, packageRunCommand(scan.PackageManagers, name))
		}
	}
	for _, name := range []string{"test", "test:unit", "test:integration"} {
		if _, ok := parsed.Scripts[name]; ok {
			scan.TestCommands = append(scan.TestCommands, packageRunCommand(scan.PackageManagers, name))
		}
	}
}

func packageRunCommand(packageManagers []string, script string) string {
	for _, manager := range packageManagers {
		switch manager {
		case "pnpm":
			return "pnpm " + script
		case "yarn":
			return "yarn " + script
		case "bun":
			return "bun run " + script
		}
	}
	return "npm run " + script
}

func scanAgentInstructions(ctx context.Context, root string, scan *projectScan) error {
	candidates := map[string]bool{
		"AGENTS.md":                       true,
		"CLAUDE.md":                       true,
		".cursorrules":                    true,
		".github/copilot-instructions.md": true,
	}
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return fmt.Errorf("resolve project-relative instruction path: %w", err)
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			return handleInstructionDir(rel, entry.Name())
		}
		if isAgentInstructionFile(rel, candidates) {
			scan.AgentInstructions = append(scan.AgentInstructions, rel)
		}
		return nil
	})
}

func handleInstructionDir(rel string, name string) error {
	switch {
	case rel == ".":
		return nil
	case rel == ".productize/runs":
		return filepath.SkipDir
	case rel == ".cursor" || rel == ".codex":
		return nil
	case strings.HasPrefix(rel, ".cursor/") || strings.HasPrefix(rel, ".codex/"):
		return nil
	case shouldIgnoreProjectPath(name, true):
		return filepath.SkipDir
	default:
		return nil
	}
}

func isAgentInstructionFile(rel string, candidates map[string]bool) bool {
	return candidates[rel] ||
		isMarkdownFileUnder(rel, ".cursor/rules/") ||
		isMarkdownFileUnder(rel, ".codex/")
}

func isMarkdownFileUnder(rel string, prefix string) bool {
	return strings.HasPrefix(rel, prefix) && strings.HasSuffix(rel, ".md")
}

func scanWorkflowKnowledge(ctx context.Context, root string, scan *projectScan) error {
	tasksRoot := model.TasksBaseDirForWorkspace(root)
	entries, err := os.ReadDir(tasksRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read Productize tasks root: %w", err)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("scan workflow knowledge: %w", err)
		}
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == model.ArchivedWorkflowDirName {
			if err := scanArchivedWorkflows(ctx, root, filepath.Join(tasksRoot, name), scan); err != nil {
				return err
			}
			continue
		}
		if !model.IsActiveWorkflowDirName(name) {
			continue
		}
		workflowDir := filepath.Join(tasksRoot, name)
		scan.ActiveWorkflows = append(scan.ActiveWorkflows, name)
		if err := scanWorkflowADRs(ctx, root, workflowDir, scan); err != nil {
			return err
		}
		if memory := scanWorkflowMemory(root, name, workflowDir); len(memory.Sections) > 0 {
			scan.WorkflowMemories = append(scan.WorkflowMemories, memory)
		}
	}
	return nil
}

func scanArchivedWorkflows(ctx context.Context, root string, archivedRoot string, scan *projectScan) error {
	entries, err := os.ReadDir(archivedRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read archived workflows: %w", err)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("scan archived workflows: %w", err)
		}
		if !entry.IsDir() {
			continue
		}
		scan.ArchivedWorkflows = append(scan.ArchivedWorkflows, entry.Name())
		if err := scanWorkflowADRs(ctx, root, filepath.Join(archivedRoot, entry.Name()), scan); err != nil {
			return err
		}
	}
	return nil
}

func scanWorkflowADRs(ctx context.Context, root, workflowDir string, scan *projectScan) error {
	adrsDir := filepath.Join(workflowDir, "adrs")
	entries, err := os.ReadDir(adrsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read workflow ADRs: %w", err)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("scan workflow ADRs: %w", err)
		}
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
			continue
		}
		path := filepath.Join(adrsDir, entry.Name())
		content, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read workflow ADR %s: %w", path, err)
		}
		if !isAcceptedADR(string(content)) {
			continue
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return fmt.Errorf("resolve workflow ADR path: %w", err)
		}
		scan.AcceptedADRs = append(scan.AcceptedADRs, promotedADR{
			SourcePath: filepath.ToSlash(rel),
			Title:      extractMarkdownTitle(string(content), entry.Name()),
		})
	}
	return nil
}

func isAcceptedADR(content string) bool {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	inStatus := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") {
			inStatus = strings.EqualFold(strings.TrimSpace(strings.TrimPrefix(trimmed, "## ")), "Status")
			continue
		}
		if inStatus && strings.EqualFold(strings.Trim(trimmed, "[] "), "Accepted") {
			return true
		}
	}
	return false
}

func extractMarkdownTitle(content, fallback string) string {
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, "# "))
		}
	}
	return fallback
}

func scanWorkflowMemory(root, workflow string, workflowDir string) promotedWorkflowMemory {
	path := filepath.Join(workflowDir, "memory", "MEMORY.md")
	content, err := os.ReadFile(path)
	if err != nil {
		return promotedWorkflowMemory{}
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		rel = path
	}
	return promotedWorkflowMemory{
		Workflow: workflow,
		Path:     filepath.ToSlash(rel),
		Sections: extractDurableMemorySections(string(content)),
	}
}

func extractDurableMemorySections(content string) []promotedMemorySection {
	allowed := map[string]bool{
		"Shared Decisions": true,
		"Shared Learnings": true,
		"Open Risks":       true,
		"Handoffs":         true,
	}
	var result []promotedMemorySection
	var currentTitle string
	var currentLines []string
	flush := func() {
		if currentTitle == "" {
			return
		}
		lines := compactNonEmptyLines(currentLines)
		if len(lines) > 0 {
			result = append(result, promotedMemorySection{Title: currentTitle, Lines: lines})
		}
	}
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") {
			flush()
			title := strings.TrimSpace(strings.TrimPrefix(trimmed, "## "))
			if allowed[title] {
				currentTitle = title
				currentLines = nil
			} else {
				currentTitle = ""
				currentLines = nil
			}
			continue
		}
		if currentTitle != "" {
			currentLines = append(currentLines, line)
		}
	}
	flush()
	return result
}

func compactNonEmptyLines(lines []string) []string {
	result := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

func sortProjectScan(scan *projectScan) {
	sort.Strings(scan.Manifests)
	sort.Strings(scan.PackageManagers)
	sort.Strings(scan.BuildCommands)
	sort.Strings(scan.TestCommands)
	sort.Strings(scan.AgentInstructions)
	sort.Strings(scan.Documentation)
	sort.Strings(scan.ActiveWorkflows)
	sort.Strings(scan.ArchivedWorkflows)
	sort.SliceStable(scan.AcceptedADRs, func(i, j int) bool {
		return scan.AcceptedADRs[i].SourcePath < scan.AcceptedADRs[j].SourcePath
	})
	sort.SliceStable(scan.WorkflowMemories, func(i, j int) bool {
		return scan.WorkflowMemories[i].Path < scan.WorkflowMemories[j].Path
	})
	scan.Manifests = uniqueStrings(scan.Manifests)
	scan.PackageManagers = uniqueStrings(scan.PackageManagers)
	scan.BuildCommands = uniqueStrings(scan.BuildCommands)
	scan.TestCommands = uniqueStrings(scan.TestCommands)
	scan.AgentInstructions = uniqueStrings(scan.AgentInstructions)
	scan.Documentation = uniqueStrings(scan.Documentation)
}

func renderProjectDocs(scan projectScan) []generatedProjectDoc {
	return []generatedProjectDoc{
		{Name: model.ProjectInventoryFileName, Content: renderInventoryDoc(scan)},
		{Name: model.ProjectContextFileName, Content: renderContextDoc(scan)},
		{Name: model.ProjectConventionsName, Content: renderConventionsDoc(scan)},
		{Name: model.ProjectArchitectureName, Content: renderArchitectureDoc(scan)},
		{Name: model.ProjectDecisionsFileName, Content: renderDecisionsDoc(scan)},
	}
}

func renderInventoryDoc(scan projectScan) string {
	var b strings.Builder
	writeDocHeader(&b, "Project Inventory")
	writeListSection(&b, "Manifests", scan.Manifests, "No known manifest files detected.")
	writeListSection(&b, "Package Managers", scan.PackageManagers, "No package manager detected.")
	writeListSection(&b, "Build Commands", scan.BuildCommands, "No build commands detected.")
	writeListSection(&b, "Test Commands", scan.TestCommands, "No test commands detected.")
	writeListSection(&b, "Agent Instructions", scan.AgentInstructions, "No agent instruction files detected.")
	writeListSection(&b, "Documentation", scan.Documentation, "No documentation files detected.")
	writeListSection(&b, "Top-Level Directories", scan.TopLevelDirectories, "No top-level directories detected.")
	writeListSection(&b, "Top-Level Files", scan.TopLevelFiles, "No top-level files detected.")
	writeWorkflowSummary(&b, scan)
	return b.String()
}

func renderContextDoc(scan projectScan) string {
	var b strings.Builder
	writeDocHeader(&b, "Project Context")
	fmt.Fprintf(&b, "## Summary\n\n")
	fmt.Fprintf(&b, "- Workspace root: `%s`\n", scan.WorkspaceRoot)
	fmt.Fprintf(&b, "- Detected package managers: %s\n", inlineList(scan.PackageManagers, "none"))
	fmt.Fprintf(&b, "- Active Productize workflows: %d\n", len(scan.ActiveWorkflows))
	fmt.Fprintf(&b, "- Archived Productize workflows: %d\n\n", len(scan.ArchivedWorkflows))
	writeListSection(
		&b,
		"Read First",
		append([]string{}, scan.AgentInstructions...),
		"No project instruction files detected.",
	)
	writeListSection(
		&b,
		"Primary Commands",
		append(append([]string{}, scan.BuildCommands...), scan.TestCommands...),
		"No commands detected.",
	)
	fmt.Fprintf(&b, "## How To Use This Context\n\n")
	fmt.Fprintf(&b, "- Read this file before creating PRDs, TechSpecs, tasks, or implementation prompts.\n")
	fmt.Fprintf(&b, "- Use `conventions.md` for repo rules and commands.\n")
	fmt.Fprintf(&b, "- Use `decisions.md` for durable ADRs and shared workflow memory.\n")
	return b.String()
}

func renderConventionsDoc(scan projectScan) string {
	var b strings.Builder
	writeDocHeader(&b, "Project Conventions")
	writeListSection(&b, "Instruction Sources", scan.AgentInstructions, "No instruction sources detected.")
	writeListSection(&b, "Build Commands", scan.BuildCommands, "No build commands detected.")
	writeListSection(&b, "Test Commands", scan.TestCommands, "No test commands detected.")
	fmt.Fprintf(&b, "## Notes\n\n")
	fmt.Fprintf(
		&b,
		"- This file is generated from repository facts. Edit source instruction files for canonical rules.\n",
	)
	return b.String()
}

func renderArchitectureDoc(scan projectScan) string {
	var b strings.Builder
	writeDocHeader(&b, "Project Architecture")
	fmt.Fprintf(&b, "## Top-Level Layout\n\n")
	if len(scan.TopLevelDirectories) == 0 && len(scan.TopLevelFiles) == 0 {
		fmt.Fprintf(&b, "No top-level project entries detected.\n\n")
	} else {
		for _, dir := range scan.TopLevelDirectories {
			fmt.Fprintf(&b, "- `%s` directory\n", dir)
		}
		for _, file := range scan.TopLevelFiles {
			fmt.Fprintf(&b, "- `%s` file\n", file)
		}
		fmt.Fprintf(&b, "\n")
	}
	writeListSection(&b, "Documentation Surfaces", scan.Documentation, "No documentation surfaces detected.")
	writeWorkflowSummary(&b, scan)
	return b.String()
}

func renderDecisionsDoc(scan projectScan) string {
	var b strings.Builder
	writeDocHeader(&b, "Project Decisions")
	fmt.Fprintf(&b, "## Accepted ADRs\n\n")
	if len(scan.AcceptedADRs) == 0 {
		fmt.Fprintf(&b, "No accepted ADRs detected.\n\n")
	} else {
		for _, adr := range scan.AcceptedADRs {
			fmt.Fprintf(&b, "- `%s`: %s\n", adr.SourcePath, adr.Title)
		}
		fmt.Fprintf(&b, "\n")
	}
	fmt.Fprintf(&b, "## Workflow Memory\n\n")
	if len(scan.WorkflowMemories) == 0 {
		fmt.Fprintf(&b, "No durable workflow memory detected.\n")
		return b.String()
	}
	for _, memory := range scan.WorkflowMemories {
		fmt.Fprintf(&b, "### %s\n\n", memory.Workflow)
		fmt.Fprintf(&b, "Source: `%s`\n\n", memory.Path)
		for _, section := range memory.Sections {
			fmt.Fprintf(&b, "#### %s\n\n", section.Title)
			for _, line := range section.Lines {
				fmt.Fprintf(&b, "- %s\n", strings.TrimPrefix(line, "- "))
			}
			fmt.Fprintf(&b, "\n")
		}
	}
	return b.String()
}

func writeDocHeader(b *strings.Builder, title string) {
	fmt.Fprintf(b, "# %s\n\n%s\n\n", title, projectKnowledgeMarker)
	fmt.Fprintf(b, "Generated by `productize init existing`. Re-run that command to refresh this file.\n\n")
}

func writeListSection(b *strings.Builder, title string, values []string, empty string) {
	fmt.Fprintf(b, "## %s\n\n", title)
	if len(values) == 0 {
		fmt.Fprintf(b, "%s\n\n", empty)
		return
	}
	for _, value := range values {
		fmt.Fprintf(b, "- `%s`\n", value)
	}
	fmt.Fprintf(b, "\n")
}

func writeWorkflowSummary(b *strings.Builder, scan projectScan) {
	fmt.Fprintf(b, "## Productize Workflows\n\n")
	fmt.Fprintf(b, "- Active workflows: %d\n", len(scan.ActiveWorkflows))
	fmt.Fprintf(b, "- Archived workflows: %d\n", len(scan.ArchivedWorkflows))
	fmt.Fprintf(b, "- Accepted ADRs promoted: %d\n", len(scan.AcceptedADRs))
	fmt.Fprintf(b, "- Workflow memory items promoted: %d\n\n", countPromotedMemoryItems(scan.WorkflowMemories))
}

func writeProjectDocs(
	ctx context.Context,
	root string,
	docs []generatedProjectDoc,
	cfg model.ProjectAdoptionConfig,
	result *model.ProjectAdoptionResult,
) error {
	projectDir := model.ProjectBaseDirForWorkspace(root)
	for _, doc := range docs {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("write project docs: %w", err)
		}
		path := filepath.Join(projectDir, doc.Name)
		rel := filepath.ToSlash(filepath.Join(model.WorkflowRootDirName, model.WorkflowProjectDirName, doc.Name))
		action, err := classifyProjectDocWrite(path, cfg.Force)
		if err != nil {
			return err
		}
		switch action {
		case "skip":
			result.Skipped = append(result.Skipped, rel)
			result.Warnings = append(
				result.Warnings,
				rel+" exists and is not marked as Productize-generated; use --force to overwrite",
			)
			continue
		case "create":
			result.Created = append(result.Created, rel)
		case "update":
			result.Updated = append(result.Updated, rel)
		}
		if cfg.DryRun {
			continue
		}
		if err := os.MkdirAll(projectDir, 0o755); err != nil {
			return fmt.Errorf("prepare project knowledge dir: %w", err)
		}
		if err := writeProjectDocAtomically(path, []byte(doc.Content)); err != nil {
			return err
		}
	}
	return nil
}

func classifyProjectDocWrite(path string, force bool) (string, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "create", nil
		}
		return "", fmt.Errorf("read existing project doc: %w", err)
	}
	if force || strings.Contains(string(content), projectKnowledgeMarker) {
		return "update", nil
	}
	return "skip", nil
}

func writeProjectDocAtomically(path string, content []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create project doc temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := tmp.Write(content); err != nil {
		cleanup()
		return fmt.Errorf("write project doc temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close project doc temp file: %w", err)
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("chmod project doc temp file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("replace project doc: %w", err)
	}
	return nil
}

func countPromotedMemoryItems(memories []promotedWorkflowMemory) int {
	count := 0
	for _, memory := range memories {
		for _, section := range memory.Sections {
			count += len(section.Lines)
		}
	}
	return count
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func regularFileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func inlineList(values []string, empty string) string {
	if len(values) == 0 {
		return empty
	}
	quoted := make([]string, 0, len(values))
	for _, value := range values {
		quoted = append(quoted, "`"+value+"`")
	}
	return strings.Join(quoted, ", ")
}

func uniqueStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := values[:0]
	var previous string
	for i, value := range values {
		if i > 0 && value == previous {
			continue
		}
		out = append(out, value)
		previous = value
	}
	return out
}
