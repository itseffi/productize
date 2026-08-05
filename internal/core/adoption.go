package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/itseffi/productize/internal/core/frontmatter"
	"github.com/itseffi/productize/internal/core/model"
	"github.com/itseffi/productize/internal/core/projectknowledge"
	"github.com/itseffi/productize/internal/core/workspace"
)

const (
	projectKnowledgeMarker = "<!-- productize:project-knowledge v1 -->"
	adrStatusAccepted      = "accepted"
	adrStatusDeprecated    = "deprecated"
	adrStatusSuperseded    = "superseded"
)

type projectScan struct {
	Inventory           projectknowledge.Inventory
	MaxSourceBytes      int64
	MaxSectionBytes     int
	MaxDocumentBytes    int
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

	workspaceConfig, _, err := workspace.LoadConfig(ctx, root)
	if err != nil {
		return nil, fmt.Errorf("load project knowledge configuration: %w", err)
	}
	scan, err := scanExistingProjectWithConfig(ctx, root, cfg.Excludes, workspaceConfig.ProjectKnowledge)
	if err != nil {
		return nil, err
	}

	docs := renderProjectDocs(scan)
	_, limitDiagnostics := enforceProjectDocumentLimits(docs, scan.MaxDocumentBytes)
	for _, diagnostic := range limitDiagnostics {
		scan.Inventory.Diagnostics = append(scan.Inventory.Diagnostics, diagnostic)
		scan.Inventory.Summary.UnresolvedFindings++
		scan.Warnings = append(scan.Warnings, diagnostic.Message)
	}
	if len(limitDiagnostics) > 0 {
		docs = renderProjectDocs(scan)
	}
	docs, _ = enforceProjectDocumentLimits(docs, scan.MaxDocumentBytes)
	projectDir := filepath.ToSlash(filepath.Join(model.WorkflowRootDirName, model.WorkflowProjectDirName))
	result := &model.ProjectAdoptionResult{
		WorkspaceRoot:          root,
		ProjectDir:             projectDir,
		Warnings:               append([]string(nil), scan.Warnings...),
		PromotedADRs:           len(scan.AcceptedADRs),
		ImportedRepositoryADRs: scan.Inventory.Summary.RepositoryADRsImported,
		PromotedMemoryItems:    countPromotedMemoryItems(scan.WorkflowMemories),
		SourceChecksum:         checksumProjectDocs(docs),
		Inventory:              adoptionInventorySummary(scan.Inventory.Summary),
		Diagnostics:            adoptionDiagnostics(scan.Inventory.Diagnostics),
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
	return scanExistingProjectWithConfig(ctx, root, nil, workspace.ProjectKnowledgeConfig{})
}

func scanExistingProjectWithConfig(
	ctx context.Context,
	root string,
	commandExcludes []string,
	configured workspace.ProjectKnowledgeConfig,
) (projectScan, error) {
	var scan projectScan
	limits := projectKnowledgeLimits(configured)
	configuredExcludes := cloneOptionalStrings(configured.Exclude)
	inventory, err := projectknowledge.Scan(ctx, projectknowledge.Config{
		Root:     root,
		Excludes: append(configuredExcludes, commandExcludes...),
		Limits:   limits,
	})
	if err != nil {
		return scan, fmt.Errorf("inventory existing project: %w", err)
	}
	scan.Inventory = inventory
	scan.MaxSourceBytes = limits.MaxSourceBytes
	scan.MaxSectionBytes = limits.MaxSectionBytes
	scan.MaxDocumentBytes = limits.MaxDocumentBytes
	scan.Manifests = append(scan.Manifests, inventory.Manifests...)
	scan.PackageManagers = append(scan.PackageManagers, inventory.PackageManagers...)
	scan.AgentInstructions = append(scan.AgentInstructions, inventory.AgentInstructions...)
	scan.Documentation = append(scan.Documentation, inventory.Documentation...)
	scan.TopLevelDirectories = append(scan.TopLevelDirectories, inventory.TopLevelDirs...)
	scan.TopLevelFiles = append(scan.TopLevelFiles, inventory.TopLevelFiles...)
	for _, command := range inventory.Commands {
		display := displayProjectCommand(command)
		if command.Kind == "test" {
			scan.TestCommands = append(scan.TestCommands, display)
		} else {
			scan.BuildCommands = append(scan.BuildCommands, display)
		}
	}
	for _, diagnostic := range inventory.Diagnostics {
		if diagnostic.Severity == projectknowledge.SeverityInfo {
			continue
		}
		warning := diagnostic.Message
		if diagnostic.Path != "" {
			warning = diagnostic.Path + ": " + warning
		}
		scan.Warnings = append(scan.Warnings, warning)
	}
	if err := scanWorkflowKnowledge(ctx, root, &scan); err != nil {
		return scan, err
	}
	sortProjectScan(&scan)
	return scan, nil
}

func projectKnowledgeLimits(configured workspace.ProjectKnowledgeConfig) projectknowledge.Limits {
	limits := projectknowledge.Limits{
		MaxEntries:       projectknowledge.DefaultMaxEntries,
		MaxSourceBytes:   projectknowledge.DefaultMaxSourceBytes,
		MaxSectionBytes:  projectknowledge.DefaultMaxSectionBytes,
		MaxDocumentBytes: projectknowledge.DefaultMaxDocumentBytes,
	}
	if configured.MaxEntries != nil {
		limits.MaxEntries = *configured.MaxEntries
	}
	if configured.MaxSourceBytes != nil {
		limits.MaxSourceBytes = *configured.MaxSourceBytes
	}
	if configured.MaxSectionBytes != nil {
		limits.MaxSectionBytes = *configured.MaxSectionBytes
	}
	if configured.MaxDocumentBytes != nil {
		limits.MaxDocumentBytes = *configured.MaxDocumentBytes
	}
	return limits
}

func cloneOptionalStrings(values *[]string) []string {
	if values == nil {
		return nil
	}
	return append([]string(nil), (*values)...)
}

func displayProjectCommand(command projectknowledge.Command) string {
	if command.WorkingDirectory == "." {
		return command.Command
	}
	return "cd " + command.WorkingDirectory + " && " + command.Command
}

func scanWorkflowKnowledge(ctx context.Context, root string, scan *projectScan) error {
	tasksRoot := model.TasksBaseDirForWorkspace(root)
	resolvedTasksRoot, err := resolveWorkflowKnowledgePath(root, tasksRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		recordWorkflowKnowledgeDiagnostic(scan, projectknowledge.Diagnostic{
			Code:        "workflow_tasks_directory_unreadable",
			Severity:    projectknowledge.SeverityWarning,
			Path:        repositoryRelativePath(root, tasksRoot),
			Message:     "Productize tasks directory could not be inspected: " + workflowKnowledgeErrorSummary(err),
			Remediation: "Fix the Productize tasks directory and rerun onboarding.",
		})
		return nil
	}
	entries, err := os.ReadDir(resolvedTasksRoot)
	if err != nil {
		recordWorkflowKnowledgeDiagnostic(scan, projectknowledge.Diagnostic{
			Code:        "workflow_tasks_directory_unreadable",
			Severity:    projectknowledge.SeverityWarning,
			Path:        repositoryRelativePath(root, tasksRoot),
			Message:     "Productize tasks directory could not be read: " + workflowKnowledgeErrorSummary(err),
			Remediation: "Fix Productize tasks directory permissions and rerun onboarding.",
		})
		return nil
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
	resolvedArchivedRoot, err := resolveWorkflowKnowledgePath(root, archivedRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		recordWorkflowKnowledgeDiagnostic(scan, projectknowledge.Diagnostic{
			Code:        "workflow_archive_directory_unreadable",
			Severity:    projectknowledge.SeverityWarning,
			Path:        repositoryRelativePath(root, archivedRoot),
			Message:     "Archived workflow directory could not be inspected: " + workflowKnowledgeErrorSummary(err),
			Remediation: "Fix the archived workflow directory and rerun onboarding.",
		})
		return nil
	}
	entries, err := os.ReadDir(resolvedArchivedRoot)
	if err != nil {
		recordWorkflowKnowledgeDiagnostic(scan, projectknowledge.Diagnostic{
			Code:        "workflow_archive_directory_unreadable",
			Severity:    projectknowledge.SeverityWarning,
			Path:        repositoryRelativePath(root, archivedRoot),
			Message:     "Archived workflow directory could not be read: " + workflowKnowledgeErrorSummary(err),
			Remediation: "Fix archived workflow directory permissions and rerun onboarding.",
		})
		return nil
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
	if memory := scanWorkflowMemory(root, workflow, source.Dir, source.Archived, scan); len(memory.Sections) > 0 {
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
	resolvedADRsDir, err := resolveWorkflowKnowledgePath(root, adrsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		recordWorkflowKnowledgeDiagnostic(scan, projectknowledge.Diagnostic{
			Code:        "workflow_adr_directory_unreadable",
			Severity:    projectknowledge.SeverityWarning,
			Path:        repositoryRelativePath(root, adrsDir),
			Message:     "Workflow ADR directory could not be inspected: " + workflowKnowledgeErrorSummary(err),
			Remediation: "Fix the workflow ADR directory and rerun onboarding.",
		})
		return nil
	}
	entries, err := os.ReadDir(resolvedADRsDir)
	if err != nil {
		recordWorkflowKnowledgeDiagnostic(scan, projectknowledge.Diagnostic{
			Code:        "workflow_adr_directory_unreadable",
			Severity:    projectknowledge.SeverityWarning,
			Path:        repositoryRelativePath(root, adrsDir),
			Message:     "Workflow ADR directory could not be read: " + workflowKnowledgeErrorSummary(err),
			Remediation: "Fix workflow ADR directory permissions and rerun onboarding.",
		})
		return nil
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("scan workflow ADRs: %w", err)
		}
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
			continue
		}
		path := filepath.Join(adrsDir, entry.Name())
		rel := repositoryRelativePath(root, path)
		content, err := readBoundedWorkflowKnowledgeSource(root, path, scan.MaxSourceBytes)
		if err != nil {
			code := "workflow_adr_unreadable"
			if errors.Is(err, errWorkflowKnowledgeSourceTooLarge) {
				code = "workflow_adr_source_too_large"
			}
			recordWorkflowKnowledgeDiagnostic(scan, projectknowledge.Diagnostic{
				Code:        code,
				Severity:    projectknowledge.SeverityWarning,
				Path:        rel,
				Message:     "Workflow ADR could not be imported: " + workflowKnowledgeErrorSummary(err),
				Remediation: "Fix or split the workflow ADR and rerun onboarding.",
			})
			continue
		}
		adr, include, err := parsePromotedADR(string(content), entry.Name(), workflow, rel)
		if err != nil {
			recordWorkflowKnowledgeDiagnostic(scan, projectknowledge.Diagnostic{
				Code:        "workflow_adr_malformed",
				Severity:    projectknowledge.SeverityWarning,
				Path:        rel,
				Message:     "Workflow ADR could not be parsed: " + err.Error(),
				Remediation: "Fix the workflow ADR structure and rerun onboarding.",
			})
			continue
		}
		if include {
			truncatePromotedADRSections(&adr, scan.MaxSectionBytes, scan)
			scan.AcceptedADRs = append(scan.AcceptedADRs, adr)
		}
	}
	return nil
}

var (
	errWorkflowKnowledgeSourceTooLarge    = errors.New("workflow knowledge source exceeds configured limit")
	errWorkflowKnowledgeOutsideRepository = errors.New("workflow knowledge source resolves outside repository")
)

func resolveWorkflowKnowledgePath(root, sourcePath string) (string, error) {
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	resolvedPath, err := filepath.EvalSymlinks(sourcePath)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(resolvedRoot, resolvedPath)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errWorkflowKnowledgeOutsideRepository
	}
	return resolvedPath, nil
}

func readBoundedWorkflowKnowledgeSource(root, sourcePath string, maxBytes int64) ([]byte, error) {
	resolvedPath, err := resolveWorkflowKnowledgePath(root, sourcePath)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(resolvedPath)
	if err != nil {
		return nil, err
	}
	if maxBytes > 0 && info.Size() > maxBytes {
		return nil, fmt.Errorf("%w (%d bytes, limit %d)", errWorkflowKnowledgeSourceTooLarge, info.Size(), maxBytes)
	}
	return os.ReadFile(resolvedPath)
}

func workflowKnowledgeErrorSummary(err error) string {
	switch {
	case errors.Is(err, errWorkflowKnowledgeSourceTooLarge):
		return err.Error()
	case errors.Is(err, errWorkflowKnowledgeOutsideRepository):
		return "source resolves outside the repository"
	case errors.Is(err, os.ErrPermission):
		return "permission denied"
	case errors.Is(err, os.ErrNotExist):
		return "source does not exist"
	default:
		return "filesystem access failed"
	}
}

func repositoryRelativePath(root, sourcePath string) string {
	rel, err := filepath.Rel(root, sourcePath)
	if err != nil {
		return filepath.ToSlash(filepath.Base(sourcePath))
	}
	return filepath.ToSlash(rel)
}

func recordWorkflowKnowledgeDiagnostic(scan *projectScan, diagnostic projectknowledge.Diagnostic) {
	for _, existing := range scan.Inventory.Diagnostics {
		if existing == diagnostic {
			return
		}
	}
	scan.Inventory.Diagnostics = append(scan.Inventory.Diagnostics, diagnostic)
	if diagnostic.Severity != projectknowledge.SeverityInfo {
		scan.Inventory.Summary.UnresolvedFindings++
		warning := diagnostic.Message
		if diagnostic.Path != "" {
			warning = diagnostic.Path + ": " + warning
		}
		scan.Warnings = append(scan.Warnings, warning)
	}
}

func truncatePromotedADRSections(adr *promotedADR, maxBytes int, scan *projectScan) {
	sections := []struct {
		name  string
		value *string
	}{
		{name: "Decision", value: &adr.Decision},
		{name: "Consequences", value: &adr.Consequences},
		{name: "Risks", value: &adr.Risks},
		{name: "Constraints", value: &adr.Constraints},
	}
	for _, section := range sections {
		truncated, changed := truncateProjectKnowledgeMarkdown(*section.value, maxBytes)
		if !changed {
			continue
		}
		*section.value = truncated
		recordWorkflowKnowledgeDiagnostic(scan, projectknowledge.Diagnostic{
			Code:        "workflow_adr_section_truncated",
			Severity:    projectknowledge.SeverityWarning,
			Path:        adr.SourcePath,
			Message:     fmt.Sprintf("Workflow ADR section %q was truncated to %d bytes.", section.name, maxBytes),
			Remediation: "Keep durable workflow ADR sections concise and rerun onboarding.",
		})
	}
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
	case adrStatusAccepted, adrStatusDeprecated, adrStatusSuperseded:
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
	case adrStatusAccepted, adrStatusDeprecated, adrStatusSuperseded, "proposed":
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

func scanWorkflowMemory(
	root,
	workflow,
	workflowDir string,
	archived bool,
	scan *projectScan,
) promotedWorkflowMemory {
	path := filepath.Join(workflowDir, "memory", "MEMORY.md")
	rel := repositoryRelativePath(root, path)
	content, err := readBoundedWorkflowKnowledgeSource(root, path, scan.MaxSourceBytes)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			code := "workflow_memory_unreadable"
			if errors.Is(err, errWorkflowKnowledgeSourceTooLarge) {
				code = "workflow_memory_source_too_large"
			}
			recordWorkflowKnowledgeDiagnostic(scan, projectknowledge.Diagnostic{
				Code:        code,
				Severity:    projectknowledge.SeverityWarning,
				Path:        rel,
				Message:     "Workflow memory could not be imported: " + workflowKnowledgeErrorSummary(err),
				Remediation: "Fix or split workflow memory and rerun onboarding.",
			})
		}
		return promotedWorkflowMemory{}
	}
	return promotedWorkflowMemory{
		Workflow: workflow,
		Path:     rel,
		Archived: archived,
		Sections: extractDurableMemorySections(string(content), rel, scan.MaxSectionBytes, scan),
	}
}

func extractDurableMemorySections(
	content,
	sourcePath string,
	maxSectionBytes int,
	scan *projectScan,
) []promotedMemorySection {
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
		sectionContent := strings.TrimSpace(strings.Join(currentLines, "\n"))
		sectionContent, truncated := truncateProjectKnowledgeMarkdown(sectionContent, maxSectionBytes)
		if truncated {
			recordWorkflowKnowledgeDiagnostic(scan, projectknowledge.Diagnostic{
				Code:     "workflow_memory_section_truncated",
				Severity: projectknowledge.SeverityWarning,
				Path:     sourcePath,
				Message: fmt.Sprintf(
					"Workflow memory section %q was truncated to %d bytes.",
					currentTitle,
					maxSectionBytes,
				),
				Remediation: "Keep durable workflow memory sections concise and rerun onboarding.",
			})
		}
		lines := compactNonEmptyLines(strings.Split(sectionContent, "\n"))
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
	fmt.Fprintf(&b, "- Detected package managers: %s\n", inlineList(scan.PackageManagers))
	fmt.Fprintf(&b, "- Detected repository units: %d\n", len(scan.Inventory.Units))
	fmt.Fprintf(&b, "- Active Productize workflows: %d\n", len(scan.ActiveWorkflows))
	fmt.Fprintf(&b, "- Archived Productize workflows: %d\n\n", len(scan.ArchivedWorkflows))
	writeKnowledgeCoverage(&b, scan.Inventory.Summary)
	writeRepositoryUnits(&b, scan.Inventory.Units)
	readFirst := append([]string{}, scan.AgentInstructions...)
	readFirst = append(readFirst, scan.Documentation...)
	readFirst = append(readFirst, scan.Inventory.Automation...)
	sort.Strings(readFirst)
	readFirst = uniqueStrings(readFirst)
	writeListSection(
		&b,
		"Read First",
		readFirst,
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
	writeListSection(&b, "Automation Sources", scan.Inventory.Automation, "No CI automation sources detected.")
	writeQualifiedCommands(&b, scan.Inventory.Commands, scan.BuildCommands, scan.TestCommands)
	writeImportedExcerpts(&b, scan.Inventory.Excerpts, "conventions", "Imported Convention Sources")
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
	writeRepositoryUnits(&b, scan.Inventory.Units)
	writeImportedExcerpts(&b, scan.Inventory.Excerpts, "architecture", "Imported Architecture Sources")
	writeRepositoryArchitectureADRs(&b, scan.Inventory.RepositoryADRs)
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
	writeRepositoryDecisions(&b, scan.Inventory.RepositoryADRs)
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
	writeImportedExcerpts(&b, scan.Inventory.Excerpts, "constraints", "Imported Constraint Sources")
	writeRepositoryADRConstraints(&b, scan.Inventory.RepositoryADRs)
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

func writeKnowledgeCoverage(b *strings.Builder, summary projectknowledge.Summary) {
	status := "complete"
	if summary.UnresolvedFindings > 0 {
		status = "requires review"
	}
	fmt.Fprintf(b, "## Knowledge Coverage\n\n")
	fmt.Fprintf(b, "- Status: `%s`\n", status)
	fmt.Fprintf(b, "- Inventory checksum: `%s`\n", summary.Checksum)
	fmt.Fprintf(b, "- Files detected: %d\n", summary.FilesDetected)
	fmt.Fprintf(b, "- Repository units detected: %d\n", summary.UnitsDetected)
	fmt.Fprintf(b, "- Commands detected: %d\n", summary.CommandsDetected)
	fmt.Fprintf(b, "- Documentation sources detected: %d\n", summary.DocumentationDetected)
	fmt.Fprintf(b, "- CI automation sources detected: %d\n", summary.AutomationDetected)
	fmt.Fprintf(b, "- Documentation sections imported: %d\n", summary.SectionsImported)
	fmt.Fprintf(b, "- Repository ADRs detected: %d\n", summary.RepositoryADRsDetected)
	fmt.Fprintf(b, "- Repository ADRs imported: %d\n", summary.RepositoryADRsImported)
	fmt.Fprintf(b, "- Unresolved findings: %d\n\n", summary.UnresolvedFindings)
}

func writeRepositoryUnits(b *strings.Builder, units []projectknowledge.Unit) {
	fmt.Fprintf(b, "## Repository Units\n\n")
	if len(units) == 0 {
		fmt.Fprintf(b, "No package or service units detected.\n\n")
		return
	}
	for _, unit := range units {
		if unit.Name == "" {
			fmt.Fprintf(b, "### `%s` (%s)\n\n", unit.Path, unit.Ecosystem)
		} else {
			fmt.Fprintf(b, "### `%s` (%s service `%s`)\n\n", unit.Path, unit.Ecosystem, unit.Name)
		}
		fmt.Fprintf(b, "- Manifests: %s\n", inlineList(unit.Manifests))
		fmt.Fprintf(b, "- Frameworks: %s\n", inlineList(unit.Frameworks))
		if len(unit.Commands) > 0 {
			fmt.Fprintf(b, "- Commands:\n")
			for _, command := range unit.Commands {
				fmt.Fprintf(b, "  - %s: `%s`\n", command.Kind, command.Command)
			}
		}
		fmt.Fprintf(b, "\n")
	}
}

func writeQualifiedCommands(
	b *strings.Builder,
	commands []projectknowledge.Command,
	legacyBuild []string,
	legacyTest []string,
) {
	fmt.Fprintf(b, "## Commands By Working Directory\n\n")
	if len(commands) == 0 {
		fallback := append(append([]string{}, legacyBuild...), legacyTest...)
		if len(fallback) == 0 {
			fmt.Fprintf(b, "No commands detected.\n\n")
			return
		}
		fmt.Fprintf(b, "### `.`\n\n")
		for _, command := range fallback {
			fmt.Fprintf(b, "- `%s`\n", command)
		}
		fmt.Fprintf(b, "\n")
		return
	}
	current := ""
	for _, command := range commands {
		if command.WorkingDirectory != current {
			current = command.WorkingDirectory
			fmt.Fprintf(b, "### `%s`\n\n", current)
		}
		fmt.Fprintf(b, "- %s: `%s`\n", command.Kind, command.Command)
	}
	fmt.Fprintf(b, "\n")
}

func writeImportedExcerpts(
	b *strings.Builder,
	excerpts []projectknowledge.Excerpt,
	category string,
	heading string,
) {
	fmt.Fprintf(b, "## %s\n\n", heading)
	wrote := false
	for _, excerpt := range excerpts {
		if excerpt.Category != category {
			continue
		}
		fmt.Fprintf(b, "### %s\n\n", excerpt.Heading)
		fmt.Fprintf(b, "Source: `%s`\n\n", excerpt.Path)
		fmt.Fprintf(b, "%s\n\n", excerpt.Content)
		wrote = true
	}
	if !wrote {
		fmt.Fprintf(b, "No explicitly headed %s sections detected.\n\n", category)
	}
}

func writeRepositoryDecisions(b *strings.Builder, adrs []projectknowledge.RepositoryADR) {
	fmt.Fprintf(b, "## Repository ADRs\n\n")
	wrote := false
	for index := range adrs {
		if !isCanonicalRepositoryADR(adrs[index].Status) {
			continue
		}
		writeRepositoryADR(b, &adrs[index], true)
		wrote = true
	}
	if !wrote {
		fmt.Fprintf(b, "No accepted, deprecated, or superseded repository ADRs detected.\n\n")
	}
	fmt.Fprintf(b, "## Non-Canonical Repository ADRs\n\n")
	wrote = false
	for index := range adrs {
		adr := &adrs[index]
		if isCanonicalRepositoryADR(adr.Status) {
			continue
		}
		fmt.Fprintf(b, "- `%s`: %s — status `%s`, source `%s`\n", adr.Identity, adr.Title, adr.Status, adr.SourcePath)
		wrote = true
	}
	if !wrote {
		fmt.Fprintf(b, "No proposed or rejected repository ADRs detected.\n")
	}
	fmt.Fprintf(b, "\n")
}

func writeRepositoryArchitectureADRs(b *strings.Builder, adrs []projectknowledge.RepositoryADR) {
	fmt.Fprintf(b, "## Repository Architecture ADRs\n\n")
	wrote := false
	for index := range adrs {
		adr := &adrs[index]
		if !isCanonicalRepositoryADR(adr.Status) ||
			(adr.Kind != "architecture" && !strings.Contains(strings.ToLower(adr.SourcePath), "architecture")) {
			continue
		}
		writeRepositoryADR(b, adr, false)
		wrote = true
	}
	if !wrote {
		fmt.Fprintf(b, "No architecture-classified repository ADRs detected.\n\n")
	}
}

func writeRepositoryADRConstraints(b *strings.Builder, adrs []projectknowledge.RepositoryADR) {
	fmt.Fprintf(b, "## Repository ADR Constraints And Risks\n\n")
	wrote := false
	for index := range adrs {
		adr := &adrs[index]
		if !isCanonicalRepositoryADR(adr.Status) || (adr.Constraints == "" && adr.Risks == "") {
			continue
		}
		fmt.Fprintf(b, "### `%s`: %s\n\n", adr.Identity, adr.Title)
		fmt.Fprintf(b, "Source: `%s`\n\n", adr.SourcePath)
		writeMarkdownSubsection(b, "Constraints", adr.Constraints)
		writeMarkdownSubsection(b, "Risks", adr.Risks)
		wrote = true
	}
	if !wrote {
		fmt.Fprintf(b, "No repository ADR constraints or risks detected.\n\n")
	}
}

func writeRepositoryADR(
	b *strings.Builder,
	adr *projectknowledge.RepositoryADR,
	includeConsequences bool,
) {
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
		fmt.Fprintf(b, "- Supersedes: %s\n", inlineList(adr.Supersedes))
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

func isCanonicalRepositoryADR(status string) bool {
	return status == adrStatusAccepted || status == adrStatusDeprecated || status == adrStatusSuperseded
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
		fmt.Fprintf(b, "- Supersedes: %s\n", inlineList(adr.Supersedes))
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
	fmt.Fprintf(b, "- Productize workflow ADRs promoted: %d\n", len(scan.AcceptedADRs))
	fmt.Fprintf(b, "- Repository ADRs imported: %d\n", scan.Inventory.Summary.RepositoryADRsImported)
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

func truncateProjectKnowledgeMarkdown(value string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(value) <= maxBytes {
		return value, false
	}
	const note = "\n\n[Truncated by Productize]"
	if maxBytes <= len(note) {
		return truncateProjectKnowledgeUTF8(value, maxBytes), true
	}
	prefix := truncateProjectKnowledgeUTF8(value, maxBytes-len(note)-4)
	if boundary := strings.LastIndexByte(prefix, '\n'); boundary > 0 {
		prefix = prefix[:boundary]
	}
	fence := openProjectKnowledgeMarkdownFence(prefix)
	suffix := note
	if fence != "" {
		suffix = "\n" + fence + note
	}
	for len(prefix)+len(suffix) > maxBytes && prefix != "" {
		prefix = truncateProjectKnowledgeUTF8(prefix, len(prefix)-1)
	}
	return strings.TrimSpace(prefix) + suffix, true
}

func truncateProjectKnowledgeUTF8(value string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(value) <= maxBytes {
		return value
	}
	end := maxBytes
	for end > 0 && !utf8.ValidString(value[:end]) {
		end--
	}
	return value[:end]
}

func openProjectKnowledgeMarkdownFence(content string) string {
	open := ""
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "```") && !strings.HasPrefix(trimmed, "~~~") {
			continue
		}
		delimiter := trimmed[:3]
		switch open {
		case "":
			open = delimiter
		case delimiter:
			open = ""
		}
	}
	return open
}

func enforceProjectDocumentLimits(
	docs []generatedProjectDoc,
	maxBytes int,
) ([]generatedProjectDoc, []projectknowledge.Diagnostic) {
	if maxBytes <= 0 {
		maxBytes = projectknowledge.DefaultMaxDocumentBytes
	}
	result := make([]generatedProjectDoc, len(docs))
	copy(result, docs)
	var diagnostics []projectknowledge.Diagnostic
	for index := range result {
		if len(result[index].Content) <= maxBytes {
			continue
		}
		diagnostics = append(diagnostics, projectknowledge.Diagnostic{
			Code:     "generated_document_truncated",
			Severity: projectknowledge.SeverityWarning,
			Path: filepath.ToSlash(filepath.Join(
				model.WorkflowRootDirName,
				model.WorkflowProjectDirName,
				result[index].Name,
			)),
			Message: fmt.Sprintf(
				"Generated document %s exceeded the %d-byte limit and was truncated.",
				result[index].Name,
				maxBytes,
			),
			Remediation: "Reduce imported source sections or add project knowledge exclusions.",
		})
		result[index].Content, _ = truncateProjectKnowledgeMarkdown(result[index].Content, maxBytes)
	}
	return result, diagnostics
}

func adoptionInventorySummary(summary projectknowledge.Summary) model.ProjectInventorySummary {
	return model.ProjectInventorySummary{
		Checksum:               summary.Checksum,
		EntriesScanned:         summary.EntriesScanned,
		FilesDetected:          summary.FilesDetected,
		UnitsDetected:          summary.UnitsDetected,
		CommandsDetected:       summary.CommandsDetected,
		DocumentationDetected:  summary.DocumentationDetected,
		AutomationDetected:     summary.AutomationDetected,
		SectionsImported:       summary.SectionsImported,
		RepositoryADRsDetected: summary.RepositoryADRsDetected,
		RepositoryADRsImported: summary.RepositoryADRsImported,
		UnresolvedFindings:     summary.UnresolvedFindings,
	}
}

func adoptionDiagnostics(diagnostics []projectknowledge.Diagnostic) []model.ProjectKnowledgeDiagnostic {
	result := make([]model.ProjectKnowledgeDiagnostic, 0, len(diagnostics))
	for _, diagnostic := range diagnostics {
		result = append(result, model.ProjectKnowledgeDiagnostic{
			Code:        diagnostic.Code,
			Severity:    string(diagnostic.Severity),
			Path:        diagnostic.Path,
			Message:     diagnostic.Message,
			Remediation: diagnostic.Remediation,
		})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Path != result[j].Path {
			return result[i].Path < result[j].Path
		}
		if result[i].Code != result[j].Code {
			return result[i].Code < result[j].Code
		}
		return result[i].Message < result[j].Message
	})
	return result
}

func inlineList(values []string) string {
	if len(values) == 0 {
		return "none"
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
