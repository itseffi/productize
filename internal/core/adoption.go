package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/itseffi/productize/internal/core/frontmatter"
	"github.com/itseffi/productize/internal/core/model"
)

const (
	projectKnowledgeMarker = "<!-- productize:project-knowledge v1 -->"
	adrStatusSuperseded    = "superseded"
)

type projectScan struct {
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
	Identity     string
	SourcePath   string
	Title        string
	Kind         string
	Status       string
	Date         string
	Decision     string
	Consequences string
	Risks        string
	Constraints  string
	Supersedes   []string
	SupersededBy string
}

type promotedWorkflowMemory struct {
	Workflow string
	Path     string
	Archived bool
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

type adrFrontmatter struct {
	Kind       string   `yaml:"kind"`
	Status     string   `yaml:"status"`
	Date       string   `yaml:"date"`
	Supersedes []string `yaml:"supersedes"`
}

type workflowKnowledgeSource struct {
	Name     string
	Dir      string
	Archived bool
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
		SourceChecksum:      checksumProjectDocs(docs),
	}
	if err := writeProjectDocs(ctx, root, docs, cfg, result); err != nil {
		return result, err
	}
	sort.Strings(result.Created)
	sort.Strings(result.Updated)
	sort.Strings(result.Unchanged)
	sort.Strings(result.Skipped)
	sort.Strings(result.Warnings)
	result.Degraded = len(result.Skipped) > 0 || len(result.Warnings) > 0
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
	var scan projectScan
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
		if err := scanWorkflowKnowledgeSource(ctx, root, workflowKnowledgeSource{
			Name: name,
			Dir:  filepath.Join(tasksRoot, name),
		}, scan); err != nil {
			return err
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
		if err := scanWorkflowKnowledgeSource(ctx, root, workflowKnowledgeSource{
			Name:     entry.Name(),
			Dir:      filepath.Join(archivedRoot, entry.Name()),
			Archived: true,
		}, scan); err != nil {
			return err
		}
	}
	return nil
}

func scanWorkflowKnowledgeSource(
	ctx context.Context,
	root string,
	source workflowKnowledgeSource,
	scan *projectScan,
) error {
	workflow := canonicalWorkflowName(source.Name, source.Archived)
	if source.Archived {
		scan.ArchivedWorkflows = append(scan.ArchivedWorkflows, workflow)
	} else {
		scan.ActiveWorkflows = append(scan.ActiveWorkflows, workflow)
	}
	if err := scanWorkflowADRs(ctx, root, workflow, source.Dir, scan); err != nil {
		return err
	}
	if memory := scanWorkflowMemory(root, workflow, source.Dir, source.Archived); len(memory.Sections) > 0 {
		scan.WorkflowMemories = append(scan.WorkflowMemories, memory)
	}
	return nil
}

func canonicalWorkflowName(name string, archived bool) string {
	if !archived {
		return name
	}
	parts := strings.SplitN(name, "-", 3)
	if len(parts) != 3 {
		return name
	}
	if isDecimalWithLength(parts[0], 13) && isLowerAlphaNumeric(parts[1], 1, 8) {
		return parts[2]
	}
	if isDecimalWithLength(parts[0], 8) && isDecimalWithLength(parts[1], 6) {
		return parts[2]
	}
	return name
}

func isDecimalWithLength(value string, length int) bool {
	if len(value) != length {
		return false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func isLowerAlphaNumeric(value string, minLength, maxLength int) bool {
	if len(value) < minLength || len(value) > maxLength {
		return false
	}
	for _, char := range value {
		if (char < '0' || char > '9') && (char < 'a' || char > 'z') {
			return false
		}
	}
	return true
}

func scanWorkflowADRs(ctx context.Context, root, workflow, workflowDir string, scan *projectScan) error {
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
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return fmt.Errorf("resolve workflow ADR path: %w", err)
		}
		adr, include, err := parsePromotedADR(string(content), entry.Name(), workflow, filepath.ToSlash(rel))
		if err != nil {
			scan.Warnings = append(scan.Warnings, fmt.Sprintf("%s could not be parsed: %v", filepath.ToSlash(rel), err))
			continue
		}
		if include {
			scan.AcceptedADRs = append(scan.AcceptedADRs, adr)
		}
	}
	return nil
}

func parsePromotedADR(content, filename, workflow, sourcePath string) (promotedADR, bool, error) {
	body := content
	var metadata adrFrontmatter
	parsedBody, err := frontmatter.Parse(content, &metadata)
	if err == nil {
		body = parsedBody
	} else if !errors.Is(err, frontmatter.ErrHeaderNotFound) {
		return promotedADR{}, false, fmt.Errorf("parse ADR frontmatter: %w", err)
	}

	statusValue := metadata.Status
	if strings.TrimSpace(statusValue) == "" {
		statusValue = extractMarkdownSection(body, "Status")
	}
	status, supersededBy := normalizeADRStatus(statusValue)
	switch status {
	case "accepted", "deprecated", adrStatusSuperseded:
	case "proposed", "":
		return promotedADR{}, false, nil
	default:
		return promotedADR{}, false, nil
	}

	date := strings.TrimSpace(metadata.Date)
	if date == "" {
		date = firstMarkdownValue(extractMarkdownSection(body, "Date"))
	}
	number := strings.ToUpper(strings.TrimSuffix(filename, filepath.Ext(filename)))
	adr := promotedADR{
		Identity:     workflow + "/" + number,
		SourcePath:   sourcePath,
		Title:        extractMarkdownTitle(body, filename),
		Kind:         strings.ToLower(strings.TrimSpace(metadata.Kind)),
		Status:       status,
		Date:         date,
		Decision:     extractMarkdownSection(body, "Decision"),
		Consequences: extractMarkdownSection(body, "Consequences"),
		Risks:        extractMarkdownSection(body, "Risks"),
		Constraints:  extractMarkdownSection(body, "Constraints"),
		Supersedes:   normalizeADRReferences(metadata.Supersedes),
		SupersededBy: supersededBy,
	}
	return adr, true, nil
}

func normalizeADRStatus(value string) (string, string) {
	value = firstMarkdownValue(value)
	value = strings.Trim(value, "[] `")
	lower := strings.ToLower(value)
	const supersededPrefix = "superseded by "
	if strings.HasPrefix(lower, supersededPrefix) {
		return adrStatusSuperseded, strings.TrimSpace(value[len(supersededPrefix):])
	}
	switch lower {
	case "accepted", "deprecated", adrStatusSuperseded, "proposed":
		return lower, ""
	default:
		return "", ""
	}
}

func normalizeADRReferences(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			result = append(result, value)
		}
	}
	sort.Strings(result)
	return uniqueStrings(result)
}

func firstMarkdownValue(content string) string {
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
		}
	}
	return ""
}

func extractMarkdownSection(content, title string) string {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	sectionLevel := 0
	start := -1
	for index, line := range lines {
		level, heading := markdownHeading(line)
		if level < 2 || !strings.EqualFold(heading, title) {
			continue
		}
		sectionLevel = level
		start = index + 1
		break
	}
	if start < 0 {
		return ""
	}
	end := len(lines)
	for index := start; index < len(lines); index++ {
		level, _ := markdownHeading(lines[index])
		if level > 0 && level <= sectionLevel {
			end = index
			break
		}
	}
	return strings.TrimSpace(strings.Join(lines[start:end], "\n"))
}

func markdownHeading(line string) (int, string) {
	trimmed := strings.TrimSpace(line)
	level := 0
	for level < len(trimmed) && trimmed[level] == '#' {
		level++
	}
	if level == 0 || level >= len(trimmed) || trimmed[level] != ' ' {
		return 0, ""
	}
	return level, strings.TrimSpace(trimmed[level+1:])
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

func scanWorkflowMemory(root, workflow string, workflowDir string, archived bool) promotedWorkflowMemory {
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
		Archived: archived,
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
		if scan.AcceptedADRs[i].Identity == scan.AcceptedADRs[j].Identity {
			return scan.AcceptedADRs[i].SourcePath < scan.AcceptedADRs[j].SourcePath
		}
		return scan.AcceptedADRs[i].Identity < scan.AcceptedADRs[j].Identity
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
		{Name: model.ProjectContextFileName, Content: renderContextDoc(scan)},
		{Name: model.ProjectConventionsName, Content: renderConventionsDoc(scan)},
		{Name: model.ProjectArchitectureName, Content: renderArchitectureDoc(scan)},
		{Name: model.ProjectDecisionsFileName, Content: renderDecisionsDoc(scan)},
		{Name: model.ProjectConstraintsName, Content: renderConstraintsDoc(scan)},
	}
}

func renderContextDoc(scan projectScan) string {
	var b strings.Builder
	writeDocHeader(&b, "Project Context")
	fmt.Fprintf(&b, "## Summary\n\n")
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
	fmt.Fprintf(&b, "- Use `architecture.md` for system structure and architectural decisions.\n")
	fmt.Fprintf(&b, "- Use `decisions.md` for durable ADRs and shared decisions.\n")
	fmt.Fprintf(&b, "- Use `constraints.md` for hard constraints and unresolved risks.\n")
	fmt.Fprintf(&b, "- Use optional `manual.md` for hand-authored project knowledge.\n\n")
	writeWorkflowMemorySections(
		&b,
		scan.WorkflowMemories,
		"Shared Learnings",
		"Shared Workflow Learnings",
		false,
		"No shared workflow learnings detected.",
	)
	writeWorkflowMemorySections(
		&b,
		scan.WorkflowMemories,
		"Handoffs",
		"Active Workflow Handoffs",
		true,
		"No active workflow handoffs detected.",
	)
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
	fmt.Fprintf(&b, "## Architectural Decisions\n\n")
	wroteArchitecture := false
	for index := range scan.AcceptedADRs {
		adr := &scan.AcceptedADRs[index]
		if adr.Kind != "architecture" {
			continue
		}
		writePromotedADR(&b, adr, false)
		wroteArchitecture = true
	}
	if !wroteArchitecture {
		fmt.Fprintf(&b, "No architecture-classified ADRs detected.\n\n")
	}
	writeWorkflowSummary(&b, scan)
	return b.String()
}

func renderDecisionsDoc(scan projectScan) string {
	var b strings.Builder
	writeDocHeader(&b, "Project Decisions")
	fmt.Fprintf(&b, "## Durable ADRs\n\n")
	if len(scan.AcceptedADRs) == 0 {
		fmt.Fprintf(&b, "No accepted, deprecated, or superseded ADRs detected.\n\n")
	} else {
		for index := range scan.AcceptedADRs {
			writePromotedADR(&b, &scan.AcceptedADRs[index], true)
		}
	}
	writeWorkflowMemorySections(
		&b,
		scan.WorkflowMemories,
		"Shared Decisions",
		"Shared Workflow Decisions",
		false,
		"No shared workflow decisions detected.",
	)
	return b.String()
}

func renderConstraintsDoc(scan projectScan) string {
	var b strings.Builder
	writeDocHeader(&b, "Project Constraints")
	fmt.Fprintf(&b, "## ADR Constraints And Risks\n\n")
	wroteADR := false
	for index := range scan.AcceptedADRs {
		adr := &scan.AcceptedADRs[index]
		if adr.Constraints == "" && adr.Risks == "" {
			continue
		}
		fmt.Fprintf(&b, "### `%s`: %s\n\n", adr.Identity, adr.Title)
		fmt.Fprintf(&b, "Source: `%s`\n\n", adr.SourcePath)
		writeMarkdownSubsection(&b, "Constraints", adr.Constraints)
		writeMarkdownSubsection(&b, "Risks", adr.Risks)
		wroteADR = true
	}
	if !wroteADR {
		fmt.Fprintf(&b, "No ADR constraints or risks detected.\n\n")
	}
	writeWorkflowMemorySections(
		&b,
		scan.WorkflowMemories,
		"Open Risks",
		"Open Workflow Risks",
		false,
		"No open workflow risks detected.",
	)
	return b.String()
}

func writePromotedADR(b *strings.Builder, adr *promotedADR, includeConsequences bool) {
	fmt.Fprintf(b, "### `%s`: %s\n\n", adr.Identity, adr.Title)
	fmt.Fprintf(b, "- Status: `%s`\n", adr.Status)
	if adr.Kind != "" {
		fmt.Fprintf(b, "- Kind: `%s`\n", adr.Kind)
	}
	if adr.Date != "" {
		fmt.Fprintf(b, "- Date: `%s`\n", adr.Date)
	}
	fmt.Fprintf(b, "- Source: `%s`\n", adr.SourcePath)
	if len(adr.Supersedes) > 0 {
		fmt.Fprintf(b, "- Supersedes: %s\n", inlineList(adr.Supersedes, "none"))
	}
	if adr.SupersededBy != "" {
		fmt.Fprintf(b, "- Superseded by: `%s`\n", adr.SupersededBy)
	}
	fmt.Fprintf(b, "\n")
	writeMarkdownSubsection(b, "Decision", adr.Decision)
	if includeConsequences {
		writeMarkdownSubsection(b, "Consequences", adr.Consequences)
	}
}

func writeMarkdownSubsection(b *strings.Builder, title, content string) {
	if strings.TrimSpace(content) == "" {
		return
	}
	fmt.Fprintf(b, "#### %s\n\n%s\n\n", title, content)
}

func writeWorkflowMemorySections(
	b *strings.Builder,
	memories []promotedWorkflowMemory,
	sectionTitle string,
	heading string,
	activeOnly bool,
	empty string,
) {
	fmt.Fprintf(b, "## %s\n\n", heading)
	wrote := false
	for _, memory := range memories {
		if activeOnly && memory.Archived {
			continue
		}
		for _, section := range memory.Sections {
			if section.Title != sectionTitle {
				continue
			}
			fmt.Fprintf(b, "### %s\n\n", memory.Workflow)
			fmt.Fprintf(b, "Source: `%s`\n\n", memory.Path)
			for _, line := range section.Lines {
				fmt.Fprintf(b, "- %s\n", strings.TrimPrefix(line, "- "))
			}
			fmt.Fprintf(b, "\n")
			wrote = true
		}
	}
	if !wrote {
		fmt.Fprintf(b, "%s\n\n", empty)
	}
}

func writeDocHeader(b *strings.Builder, title string) {
	fmt.Fprintf(b, "# %s\n\n%s\n\n", title, projectKnowledgeMarker)
	fmt.Fprintf(b, "Generated by Productize. Run `productize sync` to refresh this file.\n\n")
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
	fmt.Fprintf(b, "- Durable ADRs promoted: %d\n", len(scan.AcceptedADRs))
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
		action, err := classifyProjectDocWrite(path, []byte(doc.Content), cfg.Force)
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
		case "unchanged":
			result.Unchanged = append(result.Unchanged, rel)
			continue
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

func classifyProjectDocWrite(path string, desired []byte, force bool) (string, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "create", nil
		}
		return "", fmt.Errorf("read existing project doc: %w", err)
	}
	if bytes.Equal(content, desired) {
		return "unchanged", nil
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
			if memory.Archived && section.Title == "Handoffs" {
				continue
			}
			count += len(section.Lines)
		}
	}
	return count
}

func checksumProjectDocs(docs []generatedProjectDoc) string {
	var source strings.Builder
	for _, doc := range docs {
		source.WriteString(doc.Name)
		source.WriteByte(0)
		source.WriteString(doc.Content)
		source.WriteByte(0)
	}
	sum := sha256.Sum256([]byte(source.String()))
	return fmt.Sprintf("%x", sum)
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
