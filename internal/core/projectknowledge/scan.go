package projectknowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

var errEntryLimit = errors.New("project knowledge entry limit reached")

type scanState struct {
	ctx         context.Context
	root        string
	limits      Limits
	excludes    []string
	invalidGlob map[string]bool
	files       []string
	fileSet     map[string]bool
	inv         Inventory
	unitIndex   map[string]int
}

// Scan inventories a repository and returns normalized partial results when a
// source is malformed or a deterministic resource limit is reached.
func Scan(ctx context.Context, cfg Config) (Inventory, error) {
	root, err := canonicalRoot(cfg.Root)
	if err != nil {
		return Inventory{}, err
	}
	limits := normalizeLimits(cfg.Limits)
	state := &scanState{
		ctx:         ctx,
		root:        root,
		limits:      limits,
		excludes:    normalizeStrings(cfg.Excludes),
		invalidGlob: make(map[string]bool),
		fileSet:     make(map[string]bool),
		unitIndex:   make(map[string]int),
	}
	if err := state.walk(); err != nil {
		return Inventory{}, err
	}
	state.detect()
	state.normalize()
	return state.inv, nil
}

func canonicalRoot(value string) (string, error) {
	root := strings.TrimSpace(value)
	if root == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("get working directory: %w", err)
		}
		root = cwd
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolve repository root: %w", err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", fmt.Errorf("resolve repository root symlinks: %w", err)
	}
	info, err := os.Stat(realRoot)
	if err != nil {
		return "", fmt.Errorf("stat repository root: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("repository root is not a directory: %s", realRoot)
	}
	return filepath.Clean(realRoot), nil
}

func normalizeLimits(limits Limits) Limits {
	if limits.MaxEntries <= 0 {
		limits.MaxEntries = DefaultMaxEntries
	}
	if limits.MaxSourceBytes <= 0 {
		limits.MaxSourceBytes = DefaultMaxSourceBytes
	}
	if limits.MaxSectionBytes <= 0 {
		limits.MaxSectionBytes = DefaultMaxSectionBytes
	}
	if limits.MaxDocumentBytes <= 0 {
		limits.MaxDocumentBytes = DefaultMaxDocumentBytes
	}
	return limits
}

func (s *scanState) walk() error {
	err := filepath.WalkDir(s.root, s.visitPath)
	if errors.Is(err, errEntryLimit) {
		s.addDiagnostic(Diagnostic{
			Code:        "inventory_entry_limit_reached",
			Severity:    SeverityWarning,
			Message:     fmt.Sprintf("Repository inventory stopped after %d entries.", s.limits.MaxEntries),
			Remediation: "Add [project_knowledge] exclusions or --exclude patterns and rerun onboarding.",
		})
		return nil
	}
	if err != nil {
		return err
	}
	return nil
}

func (s *scanState) visitPath(filePath string, entry fs.DirEntry, walkErr error) error {
	if err := s.ctx.Err(); err != nil {
		return fmt.Errorf("scan repository: %w", err)
	}
	rel, err := filepath.Rel(s.root, filePath)
	if err != nil {
		return fmt.Errorf("resolve repository-relative path: %w", err)
	}
	rel = filepath.ToSlash(rel)
	if rel == "." {
		return nil
	}
	if walkErr != nil {
		return s.recordUnreadablePath(rel, entry, walkErr)
	}
	if s.shouldPrune(rel, entry) {
		if entry.IsDir() {
			return filepath.SkipDir
		}
		return nil
	}
	if s.inv.Summary.EntriesScanned >= s.limits.MaxEntries {
		return errEntryLimit
	}
	s.inv.Summary.EntriesScanned++
	if entry.IsDir() {
		s.recordDirectory(rel)
		return nil
	}
	if entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
		return nil
	}
	s.recordFile(rel)
	return nil
}

func (s *scanState) recordUnreadablePath(rel string, entry fs.DirEntry, walkErr error) error {
	s.addDiagnostic(Diagnostic{
		Code:        "inventory_path_unreadable",
		Severity:    SeverityWarning,
		Path:        rel,
		Message:     "Repository path could not be read: " + filesystemErrorSummary(walkErr),
		Remediation: "Fix path permissions and rerun onboarding.",
	})
	if entry != nil && entry.IsDir() {
		return filepath.SkipDir
	}
	return nil
}

func (s *scanState) recordDirectory(rel string) {
	if !strings.Contains(rel, "/") {
		s.inv.TopLevelDirs = append(s.inv.TopLevelDirs, rel+"/")
	}
}

func (s *scanState) recordFile(rel string) {
	s.files = append(s.files, rel)
	s.fileSet[rel] = true
	if !strings.Contains(rel, "/") {
		s.inv.TopLevelFiles = append(s.inv.TopLevelFiles, rel)
	}
}

func (s *scanState) shouldPrune(rel string, entry fs.DirEntry) bool {
	if matchesBuiltinPrune(rel, entry.IsDir()) {
		return true
	}
	for _, pattern := range s.excludes {
		matched, err := matchExclude(pattern, rel, entry.IsDir())
		if err != nil {
			if !s.invalidGlob[pattern] {
				s.invalidGlob[pattern] = true
				s.addDiagnostic(Diagnostic{
					Code:        "invalid_exclude_pattern",
					Severity:    SeverityWarning,
					Path:        pattern,
					Message:     "Exclude pattern is invalid: " + err.Error(),
					Remediation: "Use a valid slash-separated glob pattern.",
				})
			}
			continue
		}
		if matched {
			return true
		}
	}
	return false
}

func matchesBuiltinPrune(rel string, isDir bool) bool {
	if rel == ".productize" || strings.HasPrefix(rel, ".productize/") {
		return true
	}
	base := path.Base(rel)
	switch base {
	case ".git", ".hg", ".svn":
		return true
	}
	if !isDir {
		return false
	}
	switch base {
	case "node_modules", "vendor", "dist", "build", "target",
		"generated", ".next", "out", "coverage", ".cache", ".turbo", ".venv", "venv", "__pycache__",
		".pytest_cache", ".mypy_cache", ".ruff_cache", ".tox", ".nox", "bin", "obj":
		return true
	}
	if strings.HasPrefix(base, ".") {
		return base != ".github" && base != ".cursor" && base != ".codex" &&
			base != ".circleci" && base != ".buildkite"
	}
	return false
}

func matchExclude(pattern, rel string, isDir bool) (bool, error) {
	pattern = strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(pattern)), "./")
	pattern = strings.TrimSuffix(pattern, "/")
	if pattern == "" {
		return false, nil
	}
	if strings.HasSuffix(pattern, "/**") {
		prefix := strings.TrimSuffix(pattern, "/**")
		return rel == prefix || strings.HasPrefix(rel, prefix+"/"), nil
	}
	if !strings.ContainsAny(pattern, "*?[") {
		return rel == pattern || (isDir && strings.HasPrefix(rel, pattern+"/")) ||
			strings.HasPrefix(rel, pattern+"/"), nil
	}
	matched, err := path.Match(pattern, rel)
	if err != nil || matched {
		return matched, err
	}
	if !strings.Contains(pattern, "/") {
		return path.Match(pattern, path.Base(rel))
	}
	return false, nil
}

func (s *scanState) readSource(rel string) ([]byte, bool) {
	info, err := os.Stat(filepath.Join(s.root, filepath.FromSlash(rel)))
	if err != nil {
		s.addDiagnostic(Diagnostic{
			Code: "source_unreadable", Severity: SeverityWarning, Path: rel,
			Message:     "Source could not be inspected: " + filesystemErrorSummary(err),
			Remediation: "Fix path permissions and rerun onboarding.",
		})
		return nil, false
	}
	if info.Size() > s.limits.MaxSourceBytes {
		s.addDiagnostic(Diagnostic{
			Code: "source_too_large", Severity: SeverityWarning, Path: rel,
			Message:     fmt.Sprintf("Source exceeds the %d-byte parsing limit.", s.limits.MaxSourceBytes),
			Remediation: "Split the source or capture essential guidance in a smaller project document.",
		})
		return nil, false
	}
	content, err := os.ReadFile(filepath.Join(s.root, filepath.FromSlash(rel)))
	if err != nil {
		s.addDiagnostic(Diagnostic{
			Code: "source_unreadable", Severity: SeverityWarning, Path: rel,
			Message:     "Source could not be read: " + filesystemErrorSummary(err),
			Remediation: "Fix path permissions and rerun onboarding.",
		})
		return nil, false
	}
	return content, true
}

func filesystemErrorSummary(err error) string {
	switch {
	case errors.Is(err, os.ErrPermission):
		return "permission denied"
	case errors.Is(err, os.ErrNotExist):
		return "source does not exist"
	default:
		return "filesystem access failed"
	}
}

func (s *scanState) addDiagnostic(diagnostic Diagnostic) {
	s.inv.Diagnostics = append(s.inv.Diagnostics, diagnostic)
}

func (s *scanState) normalize() {
	s.inv.Files = normalizeStrings(s.files)
	s.inv.TopLevelDirs = normalizeStrings(s.inv.TopLevelDirs)
	s.inv.TopLevelFiles = normalizeStrings(s.inv.TopLevelFiles)
	s.inv.Manifests = normalizeStrings(s.inv.Manifests)
	s.inv.PackageManagers = normalizeStrings(s.inv.PackageManagers)
	s.inv.AgentInstructions = normalizeStrings(s.inv.AgentInstructions)
	s.inv.Documentation = normalizeStrings(s.inv.Documentation)
	s.inv.Automation = normalizeStrings(s.inv.Automation)
	for index := range s.inv.Units {
		unit := &s.inv.Units[index]
		unit.Frameworks = normalizeStrings(unit.Frameworks)
		unit.Manifests = normalizeStrings(unit.Manifests)
		sortCommands(unit.Commands)
		unit.Commands = uniqueCommands(unit.Commands)
	}
	sort.Slice(s.inv.Units, func(i, j int) bool {
		if s.inv.Units[i].Path != s.inv.Units[j].Path {
			return s.inv.Units[i].Path < s.inv.Units[j].Path
		}
		if s.inv.Units[i].Ecosystem != s.inv.Units[j].Ecosystem {
			return s.inv.Units[i].Ecosystem < s.inv.Units[j].Ecosystem
		}
		return s.inv.Units[i].Name < s.inv.Units[j].Name
	})
	sortCommands(s.inv.Commands)
	s.inv.Commands = uniqueCommands(s.inv.Commands)
	sort.Slice(s.inv.Excerpts, func(i, j int) bool {
		if s.inv.Excerpts[i].Path == s.inv.Excerpts[j].Path {
			return s.inv.Excerpts[i].Heading < s.inv.Excerpts[j].Heading
		}
		return s.inv.Excerpts[i].Path < s.inv.Excerpts[j].Path
	})
	sort.Slice(s.inv.RepositoryADRs, func(i, j int) bool {
		if s.inv.RepositoryADRs[i].Identity == s.inv.RepositoryADRs[j].Identity {
			return s.inv.RepositoryADRs[i].SourcePath < s.inv.RepositoryADRs[j].SourcePath
		}
		return s.inv.RepositoryADRs[i].Identity < s.inv.RepositoryADRs[j].Identity
	})
	sort.Slice(s.inv.Diagnostics, func(i, j int) bool {
		left, right := s.inv.Diagnostics[i], s.inv.Diagnostics[j]
		if left.Path != right.Path {
			return left.Path < right.Path
		}
		if left.Code != right.Code {
			return left.Code < right.Code
		}
		if left.Message != right.Message {
			return left.Message < right.Message
		}
		if left.Severity != right.Severity {
			return left.Severity < right.Severity
		}
		return left.Remediation < right.Remediation
	})
	s.inv.Diagnostics = uniqueDiagnostics(s.inv.Diagnostics)
	s.inv.Summary.FilesDetected = len(s.inv.Files)
	s.inv.Summary.UnitsDetected = len(s.inv.Units)
	s.inv.Summary.CommandsDetected = len(s.inv.Commands)
	s.inv.Summary.DocumentationDetected = len(s.inv.Documentation)
	s.inv.Summary.AutomationDetected = len(s.inv.Automation)
	s.inv.Summary.SectionsImported = len(s.inv.Excerpts)
	s.inv.Summary.RepositoryADRsDetected = len(s.inv.RepositoryADRs)
	for index := range s.inv.RepositoryADRs {
		adr := &s.inv.RepositoryADRs[index]
		if isCanonicalADRStatus(adr.Status) {
			s.inv.Summary.RepositoryADRsImported++
		}
	}
	for _, diagnostic := range s.inv.Diagnostics {
		if diagnostic.Severity != SeverityInfo {
			s.inv.Summary.UnresolvedFindings++
		}
	}
	s.inv.Summary.Checksum = inventoryChecksum(s.inv)
}

func uniqueDiagnostics(diagnostics []Diagnostic) []Diagnostic {
	if len(diagnostics) < 2 {
		return diagnostics
	}
	write := 1
	for read := 1; read < len(diagnostics); read++ {
		if diagnostics[read] == diagnostics[write-1] {
			continue
		}
		diagnostics[write] = diagnostics[read]
		write++
	}
	return diagnostics[:write]
}

func normalizeStrings(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(filepath.ToSlash(value))
		if value != "" {
			result = append(result, value)
		}
	}
	sort.Strings(result)
	if len(result) < 2 {
		return result
	}
	write := 1
	for read := 1; read < len(result); read++ {
		if result[read] == result[write-1] {
			continue
		}
		result[write] = result[read]
		write++
	}
	return result[:write]
}

func sortCommands(commands []Command) {
	sort.Slice(commands, func(i, j int) bool {
		if commands[i].WorkingDirectory != commands[j].WorkingDirectory {
			return commands[i].WorkingDirectory < commands[j].WorkingDirectory
		}
		if commands[i].Kind != commands[j].Kind {
			return commands[i].Kind < commands[j].Kind
		}
		return commands[i].Command < commands[j].Command
	})
}

func uniqueCommands(commands []Command) []Command {
	if len(commands) < 2 {
		return commands
	}
	write := 1
	for read := 1; read < len(commands); read++ {
		if commands[read] == commands[write-1] {
			continue
		}
		commands[write] = commands[read]
		write++
	}
	return commands[:write]
}

func inventoryChecksum(inv Inventory) string {
	inv.Summary.Checksum = ""
	content, err := json.Marshal(inv)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}
