package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// CleanupConfig describes one conservative setup cleanup inspection.
type CleanupConfig struct {
	ResolverOptions
	Skills         []Skill
	KeepAgentNames []string
	Global         bool
	DryRun         bool
}

// AgentSkillDirectory identifies one unique physical skill directory and the
// supported agents that share it.
type AgentSkillDirectory struct {
	Path       string
	AgentNames []string
}

// CleanupCandidate is one verified Productize-managed path safe to remove.
type CleanupCandidate struct {
	Path       string      `json:"path"`
	Skill      string      `json:"skill"`
	AgentNames []string    `json:"agent_names"`
	Mode       InstallMode `json:"mode"`
	Ownership  string      `json:"ownership"`
}

// CleanupSkipped is one path preserved because ownership or content could not
// be proven safely.
type CleanupSkipped struct {
	Code        string   `json:"code"`
	Path        string   `json:"path"`
	Skill       string   `json:"skill,omitempty"`
	AgentNames  []string `json:"agent_names"`
	Message     string   `json:"message"`
	Remediation string   `json:"remediation"`
}

// CleanupFailure records an operational removal failure.
type CleanupFailure struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// CleanupPlan is the deterministic, read-only result of cleanup inspection.
type CleanupPlan struct {
	Scope                InstallScope
	KeepAgents           []Agent
	RetainedDirectories  []string
	RemovalCandidates    []CleanupCandidate
	Skipped              []CleanupSkipped
	NeedsReview          bool
	HasManagedTargets    bool
	DryRun               bool
	manifest             OwnershipManifest
	manifestPath         string
	nonRetainedRootPaths []string
}

// CleanupApplyResult reports paths removed during cleanup application.
type CleanupApplyResult struct {
	Removed []CleanupCandidate
	Failed  []CleanupFailure
}

type cleanupPlanningInputs struct {
	keepAgents    []Agent
	directories   []AgentSkillDirectory
	retained      map[string]struct{}
	canonicalRoot string
	manifest      OwnershipManifest
	manifestPath  string
	base          string
	skillsByDir   map[string]Skill
}

// ResolveAgentSkillDirectories resolves and deduplicates physical skill roots.
func ResolveAgentSkillDirectories(
	options ResolverOptions,
	agentNames []string,
	global bool,
) ([]AgentSkillDirectory, error) {
	all, err := SupportedAgents(options)
	if err != nil {
		return nil, err
	}
	selected, err := SelectAgents(all, agentNames)
	if err != nil {
		return nil, err
	}
	env, err := resolveEnvironment(options)
	if err != nil {
		return nil, err
	}
	directories := make([]AgentSkillDirectory, 0, len(selected))
	indexes := make(map[string]int, len(selected))
	for i := range selected {
		root, err := resolveAgentSkillRoot(selected[i], env, global)
		if err != nil {
			return nil, err
		}
		key := filepath.Clean(root)
		if index, ok := indexes[key]; ok {
			directories[index].AgentNames = append(directories[index].AgentNames, selected[i].Name)
			continue
		}
		indexes[key] = len(directories)
		directories = append(directories, AgentSkillDirectory{
			Path:       key,
			AgentNames: []string{selected[i].Name},
		})
	}
	slices.SortFunc(directories, func(left, right AgentSkillDirectory) int {
		return strings.Compare(left.Path, right.Path)
	})
	return directories, nil
}

// PlanCleanup inventories non-retained setup targets without mutating them.
func PlanCleanup(cfg CleanupConfig) (CleanupPlan, error) {
	if len(cfg.KeepAgentNames) == 0 {
		return CleanupPlan{}, errors.New("plan setup cleanup: keep at least one agent")
	}
	inputs, err := resolveCleanupPlanningInputs(cfg)
	if err != nil {
		return CleanupPlan{}, err
	}
	plan := CleanupPlan{
		Scope:             installScopeForGlobal(cfg.Global),
		KeepAgents:        append([]Agent(nil), inputs.keepAgents...),
		DryRun:            cfg.DryRun,
		manifest:          inputs.manifest,
		manifestPath:      inputs.manifestPath,
		RemovalCandidates: []CleanupCandidate{},
		Skipped:           []CleanupSkipped{},
	}
	for path := range inputs.retained {
		plan.RetainedDirectories = append(plan.RetainedDirectories, path)
	}
	slices.Sort(plan.RetainedDirectories)

	for i := range inputs.directories {
		directory := inputs.directories[i]
		if _, ok := inputs.retained[filepath.Clean(directory.Path)]; ok {
			continue
		}
		plan.nonRetainedRootPaths = append(plan.nonRetainedRootPaths, directory.Path)
		if err := scanCleanupDirectory(&plan, inputs, directory); err != nil {
			return CleanupPlan{}, err
		}
	}
	sortCleanupPlan(&plan)
	return plan, nil
}

func resolveCleanupPlanningInputs(cfg CleanupConfig) (cleanupPlanningInputs, error) {
	allAgents, err := SupportedAgents(cfg.ResolverOptions)
	if err != nil {
		return cleanupPlanningInputs{}, err
	}
	keepAgents, err := SelectAgents(allAgents, cfg.KeepAgentNames)
	if err != nil {
		return cleanupPlanningInputs{}, err
	}
	allNames := make([]string, 0, len(allAgents))
	for i := range allAgents {
		allNames = append(allNames, allAgents[i].Name)
	}
	directories, err := ResolveAgentSkillDirectories(cfg.ResolverOptions, allNames, cfg.Global)
	if err != nil {
		return cleanupPlanningInputs{}, err
	}
	keptNames := make([]string, 0, len(keepAgents))
	for i := range keepAgents {
		keptNames = append(keptNames, keepAgents[i].Name)
	}
	keptDirectories, err := ResolveAgentSkillDirectories(cfg.ResolverOptions, keptNames, cfg.Global)
	if err != nil {
		return cleanupPlanningInputs{}, err
	}
	retained := make(map[string]struct{}, len(keptDirectories)+1)
	for i := range keptDirectories {
		retained[filepath.Clean(keptDirectories[i].Path)] = struct{}{}
	}
	env, err := resolveEnvironment(cfg.ResolverOptions)
	if err != nil {
		return cleanupPlanningInputs{}, err
	}
	canonicalRoot := canonicalSkillsRoot(env, cfg.Global)
	if retainedTargetsUseCanonicalRoot(keptDirectories, canonicalRoot) {
		retained[filepath.Clean(canonicalRoot)] = struct{}{}
	}

	manifest, err := ReadOwnershipManifest(cfg.ResolverOptions, cfg.Global)
	if err != nil {
		return cleanupPlanningInputs{}, err
	}
	manifestPath, err := OwnershipManifestPath(cfg.ResolverOptions, cfg.Global)
	if err != nil {
		return cleanupPlanningInputs{}, err
	}
	base := env.cwd
	if cfg.Global {
		base = env.homeDir
	}
	skillsByDir := make(map[string]Skill, len(cfg.Skills))
	for i := range cfg.Skills {
		skillsByDir[sanitizeName(cfg.Skills[i].Name)] = cfg.Skills[i]
	}
	return cleanupPlanningInputs{
		keepAgents:    keepAgents,
		directories:   directories,
		retained:      retained,
		canonicalRoot: canonicalRoot,
		manifest:      manifest,
		manifestPath:  manifestPath,
		base:          base,
		skillsByDir:   skillsByDir,
	}, nil
}

func scanCleanupDirectory(
	plan *CleanupPlan,
	inputs cleanupPlanningInputs,
	directory AgentSkillDirectory,
) error {
	entries, err := os.ReadDir(directory.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read setup cleanup target %q: %w", directory.Path, err)
	}
	for _, entry := range entries {
		path := filepath.Join(directory.Path, entry.Name())
		owned := ownershipEntriesForPath(inputs.manifest.Entries, plan.Scope, inputs.base, path)
		candidate, skipped, classifyErr := classifyCleanupPath(
			path,
			entry.Name(),
			directory.AgentNames,
			owned,
			inputs.skillsByDir,
			inputs.canonicalRoot,
		)
		if classifyErr != nil {
			return classifyErr
		}
		appendCleanupClassification(plan, candidate, skipped)
	}
	return nil
}

func appendCleanupClassification(
	plan *CleanupPlan,
	candidate *CleanupCandidate,
	skipped *CleanupSkipped,
) {
	if candidate != nil {
		plan.RemovalCandidates = append(plan.RemovalCandidates, *candidate)
		plan.HasManagedTargets = true
	}
	if skipped == nil {
		return
	}
	plan.Skipped = append(plan.Skipped, *skipped)
	plan.NeedsReview = true
	if skipped.Code != "unknown_content" {
		plan.HasManagedTargets = true
	}
}

// ApplyCleanup removes only candidates proven safe by PlanCleanup.
func ApplyCleanup(ctx context.Context, plan CleanupPlan) (CleanupApplyResult, error) {
	result := CleanupApplyResult{Removed: []CleanupCandidate{}, Failed: []CleanupFailure{}}
	if plan.DryRun {
		return result, nil
	}
	removedPaths := make(map[string]struct{}, len(plan.RemovalCandidates))
	for i := range plan.RemovalCandidates {
		if err := ctx.Err(); err != nil {
			return result, fmt.Errorf("apply setup cleanup: %w", err)
		}
		candidate := plan.RemovalCandidates[i]
		if err := removeCleanupCandidate(candidate.Path); err != nil {
			result.Failed = append(result.Failed, CleanupFailure{Path: candidate.Path, Message: err.Error()})
			continue
		}
		removedPaths[filepath.Clean(candidate.Path)] = struct{}{}
		result.Removed = append(result.Removed, candidate)
	}
	for _, root := range plan.nonRetainedRootPaths {
		if err := removeEmptyDirectory(root); err != nil {
			result.Failed = append(result.Failed, CleanupFailure{Path: root, Message: err.Error()})
		}
	}
	if len(removedPaths) > 0 {
		manifest := plan.manifest
		manifest.Entries = filterRemovedOwnershipEntries(manifest.Entries, plan.Scope, plan.manifestPath, removedPaths)
		if err := writeOwnershipManifest(plan.manifestPath, manifest); err != nil {
			result.Failed = append(result.Failed, CleanupFailure{Path: plan.manifestPath, Message: err.Error()})
		}
	}
	if len(result.Failed) > 0 {
		errs := make([]error, 0, len(result.Failed))
		for i := range result.Failed {
			errs = append(errs, fmt.Errorf("%s: %s", result.Failed[i].Path, result.Failed[i].Message))
		}
		return result, errors.Join(errs...)
	}
	return result, nil
}

func resolveAgentSkillRoot(agent Agent, env resolvedEnvironment, global bool) (string, error) {
	if agent.Universal {
		return canonicalSkillsRoot(env, global), nil
	}
	root := agent.ProjectRootDir
	base := env.cwd
	if global {
		root = agent.GlobalRootDir
		base = env.homeDir
	}
	if strings.TrimSpace(root) == "" {
		return "", fmt.Errorf("agent %q does not support %s setup", agent.Name, installScopeForGlobal(global))
	}
	if !filepath.IsAbs(root) {
		root = filepath.Join(base, root)
	}
	return filepath.Clean(root), nil
}

func retainedTargetsUseCanonicalRoot(directories []AgentSkillDirectory, canonicalRoot string) bool {
	for i := range directories {
		entries, err := os.ReadDir(directories[i].Path)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			path := filepath.Join(directories[i].Path, entry.Name())
			if symlinkPointsTo(path, filepath.Join(canonicalRoot, entry.Name())) {
				return true
			}
		}
	}
	return false
}

func ownershipEntriesForPath(
	entries []OwnershipEntry,
	scope InstallScope,
	base string,
	path string,
) []OwnershipEntry {
	matched := make([]OwnershipEntry, 0)
	for i := range entries {
		if entries[i].Scope != scope {
			continue
		}
		resolved := filepath.Clean(filepath.Join(base, filepath.FromSlash(entries[i].Target)))
		if samePath(resolved, path) {
			matched = append(matched, entries[i])
		}
	}
	return matched
}

func classifyCleanupPath(
	path string,
	directoryName string,
	agentNames []string,
	owned []OwnershipEntry,
	skillsByDir map[string]Skill,
	canonicalRoot string,
) (*CleanupCandidate, *CleanupSkipped, error) {
	if len(owned) > 0 {
		return classifyOwnedCleanupPath(path, agentNames, owned, canonicalRoot)
	}
	return classifyLegacyCleanupPath(path, directoryName, agentNames, skillsByDir, canonicalRoot)
}

func classifyOwnedCleanupPath(
	path string,
	agentNames []string,
	owned []OwnershipEntry,
	canonicalRoot string,
) (*CleanupCandidate, *CleanupSkipped, error) {
	skillName := owned[0].Skill
	for i := 1; i < len(owned); i++ {
		if owned[i].Skill != skillName {
			return nil, preservedCleanupPath(
				"ambiguous_ownership",
				path,
				"",
				agentNames,
				"Ownership metadata maps this path to multiple skills",
			), nil
		}
	}
	expectedCanonical := filepath.Join(canonicalRoot, sanitizeName(skillName))
	if symlinkPointsTo(path, expectedCanonical) {
		return cleanupCandidate(path, skillName, agentNames, InstallModeSymlink, "manifest"), nil, nil
	}
	matches, err := matchesOwnedCleanupChecksum(path, owned)
	if err != nil {
		return nil, nil, err
	}
	if matches {
		return cleanupCandidate(path, skillName, agentNames, InstallModeCopy, "manifest"), nil, nil
	}
	return nil, preservedCleanupPath(
		"managed_content_drifted",
		path,
		skillName,
		agentNames,
		"Productize ownership exists, but the installed content no longer matches its recorded checksum",
	), nil
}

func matchesOwnedCleanupChecksum(path string, owned []OwnershipEntry) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return false, fmt.Errorf("inspect managed cleanup path %q: %w", path, err)
	}
	if !info.IsDir() {
		return false, nil
	}
	checksum, err := checksumInstalledDirectory(path)
	if err != nil {
		return false, fmt.Errorf("checksum managed cleanup path %q: %w", path, err)
	}
	for i := range owned {
		if owned[i].Checksum != "" && owned[i].Checksum == checksum {
			return true, nil
		}
	}
	return false, nil
}

func classifyLegacyCleanupPath(
	path string,
	directoryName string,
	agentNames []string,
	skillsByDir map[string]Skill,
	canonicalRoot string,
) (*CleanupCandidate, *CleanupSkipped, error) {
	skill, known := skillsByDir[directoryName]
	if !known {
		return nil, preservedCleanupPath(
			"unknown_content",
			path,
			"",
			agentNames,
			"This entry is not in the current Productize skill catalog",
		), nil
	}
	expectedCanonical := filepath.Join(canonicalRoot, sanitizeName(skill.Name))
	if symlinkPointsTo(path, expectedCanonical) {
		return cleanupCandidate(path, skill.Name, agentNames, InstallModeSymlink, "legacy"), nil, nil
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, fmt.Errorf("inspect legacy cleanup path %q: %w", path, err)
	}
	if info.IsDir() {
		sourceFS, sourceErr := resolveSkillSource(skill)
		if sourceErr != nil {
			return nil, nil, sourceErr
		}
		sourceDir := skill.SourceDir
		if strings.TrimSpace(sourceDir) == "" {
			sourceDir = skill.Directory
		}
		_, drifted, compareErr := compareInstalledDirectory(sourceFS, sourceDir, path, "skill")
		if compareErr != nil {
			return nil, nil, fmt.Errorf("compare legacy cleanup path %q: %w", path, compareErr)
		}
		if !drifted {
			return cleanupCandidate(path, skill.Name, agentNames, InstallModeCopy, "legacy"), nil, nil
		}
	}
	return nil, preservedCleanupPath(
		"legacy_content_drifted",
		path,
		skill.Name,
		agentNames,
		"The path resembles a Productize skill but is not byte-identical to the current source",
	), nil
}

func cleanupCandidate(
	path, skill string,
	agentNames []string,
	mode InstallMode,
	ownership string,
) *CleanupCandidate {
	return &CleanupCandidate{
		Path:       path,
		Skill:      skill,
		AgentNames: append([]string(nil), agentNames...),
		Mode:       mode,
		Ownership:  ownership,
	}
}

func preservedCleanupPath(
	code, path, skill string,
	agentNames []string,
	message string,
) *CleanupSkipped {
	return &CleanupSkipped{
		Code:        code,
		Path:        path,
		Skill:       skill,
		AgentNames:  append([]string(nil), agentNames...),
		Message:     message,
		Remediation: "Review this path manually; Productize did not delete it",
	}
}

func symlinkPointsTo(path, expectedTarget string) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return false
	}
	target, err := os.Readlink(path)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	return samePath(target, expectedTarget)
}

func sortCleanupPlan(plan *CleanupPlan) {
	slices.SortFunc(plan.RemovalCandidates, func(left, right CleanupCandidate) int {
		return strings.Compare(left.Path, right.Path)
	})
	slices.SortFunc(plan.Skipped, func(left, right CleanupSkipped) int {
		return strings.Compare(left.Path+"\x00"+left.Code, right.Path+"\x00"+right.Code)
	})
	slices.Sort(plan.nonRetainedRootPaths)
}

func removeCleanupCandidate(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("inspect cleanup candidate: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("remove managed symlink: %w", err)
		}
		return nil
	}
	if !info.IsDir() {
		return errors.New("refusing to remove a non-directory managed path")
	}
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("remove managed skill directory: %w", err)
	}
	return nil
}

func removeEmptyDirectory(path string) error {
	entries, err := os.ReadDir(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("inspect configured agent directory: %w", err)
	}
	if len(entries) != 0 {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove empty configured agent directory: %w", err)
	}
	return nil
}

func filterRemovedOwnershipEntries(
	entries []OwnershipEntry,
	scope InstallScope,
	manifestPath string,
	removed map[string]struct{},
) []OwnershipEntry {
	base := filepath.Dir(filepath.Dir(filepath.Dir(manifestPath)))
	kept := make([]OwnershipEntry, 0, len(entries))
	for i := range entries {
		if entries[i].Scope == scope {
			path := filepath.Clean(filepath.Join(base, filepath.FromSlash(entries[i].Target)))
			if _, ok := removed[path]; ok {
				continue
			}
		}
		kept = append(kept, entries[i])
	}
	return kept
}
