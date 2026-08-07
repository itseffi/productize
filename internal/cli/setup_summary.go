package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/itseffi/productize/internal/setup"
)

type setupDirectoryEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
}

type setupDirectorySummary struct {
	SelectedAgents             []string              `json:"selected_agents"`
	AgentSkillDirectories      []setupDirectoryEntry `json:"agent_skill_directories"`
	SharedProductizeMetadata   []string              `json:"shared_productize_metadata"`
	OtherAgentDirectories      []string              `json:"other_agent_directories"`
	SkillCount                 int                   `json:"skill_count"`
	OverwriteCount             int                   `json:"overwrite_count"`
	InstallMode                string                `json:"install_mode"`
	AffectedReusableAgentCount int                   `json:"affected_reusable_agent_count"`
}

type setupSummaryInventory struct {
	directories map[string]setup.InstallMode
	overwrites  map[string]struct{}
	skills      map[string]struct{}
}

func buildSetupDirectorySummary(
	resolver setup.ResolverOptions,
	cfg setup.InstallConfig,
	supportedAgents []setup.Agent,
	previews []setup.PreviewItem,
	reusableAgentPreviews []setup.ReusableAgentPreviewItem,
) (setupDirectorySummary, error) {
	selected, err := setup.SelectAgents(supportedAgents, cfg.AgentNames)
	if err != nil {
		return setupDirectorySummary{}, err
	}
	workspaceRoot, homeDir, err := resolveSetupAssetRoots(resolver)
	if err != nil {
		return setupDirectorySummary{}, err
	}

	summary := setupDirectorySummary{
		SelectedAgents:             []string{},
		AgentSkillDirectories:      []setupDirectoryEntry{},
		SharedProductizeMetadata:   []string{},
		OtherAgentDirectories:      []string{},
		InstallMode:                string(cfg.Mode),
		AffectedReusableAgentCount: len(reusableAgentPreviews),
	}
	for i := range selected {
		summary.SelectedAgents = append(summary.SelectedAgents, selected[i].DisplayName)
	}
	inventory := collectSetupSummaryInventory(cfg, previews, reusableAgentPreviews, workspaceRoot, homeDir)
	summary.AgentSkillDirectories, err = setupSummaryDirectories(
		inventory.directories,
		workspaceRoot,
		cfg.Global,
	)
	if err != nil {
		return setupDirectorySummary{}, err
	}
	summary.SharedProductizeMetadata, err = setupSummaryMetadataPaths(
		workspaceRoot,
		homeDir,
		cfg.Global,
		len(reusableAgentPreviews) > 0,
	)
	if err != nil {
		return setupDirectorySummary{}, err
	}
	summary.SkillCount = len(inventory.skills)
	summary.OverwriteCount = len(inventory.overwrites)
	return summary, nil
}

func collectSetupSummaryInventory(
	cfg setup.InstallConfig,
	previews []setup.PreviewItem,
	reusableAgentPreviews []setup.ReusableAgentPreviewItem,
	workspaceRoot string,
	homeDir string,
) setupSummaryInventory {
	inventory := setupSummaryInventory{
		directories: make(map[string]setup.InstallMode),
		overwrites:  make(map[string]struct{}),
		skills:      make(map[string]struct{}),
	}
	for i := range previews {
		addSkillPreviewToSummaryInventory(&inventory, cfg, previews[i], workspaceRoot, homeDir)
	}
	for i := range reusableAgentPreviews {
		target := setupAbsoluteSummaryPath(
			reusableAgentPreviews[i].TargetPath,
			workspaceRoot,
			homeDir,
			cfg.Global,
		)
		addSetupOverwrite(&inventory, target)
	}
	return inventory
}

func addSkillPreviewToSummaryInventory(
	inventory *setupSummaryInventory,
	cfg setup.InstallConfig,
	preview setup.PreviewItem,
	workspaceRoot string,
	homeDir string,
) {
	inventory.skills[preview.Skill.Name] = struct{}{}
	target := setupAbsoluteSummaryPath(preview.TargetPath, workspaceRoot, homeDir, cfg.Global)
	canonical := target
	if strings.TrimSpace(preview.CanonicalPath) != "" {
		canonical = setupAbsoluteSummaryPath(preview.CanonicalPath, workspaceRoot, homeDir, cfg.Global)
	}
	targetRoot := filepath.Dir(target)
	canonicalRoot := filepath.Dir(canonical)
	targetMode := cfg.Mode
	if sameInstallPath(targetRoot, canonicalRoot) {
		targetMode = setup.InstallModeCopy
	}
	inventory.directories[targetRoot] = targetMode
	if cfg.Mode == setup.InstallModeSymlink {
		inventory.directories[canonicalRoot] = setup.InstallModeCopy
		addSetupOverwrite(inventory, canonical)
	}
	addSetupOverwrite(inventory, target)
}

func addSetupOverwrite(inventory *setupSummaryInventory, path string) {
	if setupPathExists(path) {
		inventory.overwrites[filepath.Clean(path)] = struct{}{}
	}
}

func setupSummaryDirectories(
	directories map[string]setup.InstallMode,
	workspaceRoot string,
	global bool,
) ([]setupDirectoryEntry, error) {
	result := make([]setupDirectoryEntry, 0, len(directories))
	for path, mode := range directories {
		display, err := setupSummaryPath(path, workspaceRoot, global)
		if err != nil {
			return nil, err
		}
		result = append(result, setupDirectoryEntry{Path: display, Mode: string(mode)})
	}
	slices.SortFunc(result, func(left, right setupDirectoryEntry) int {
		return strings.Compare(left.Path+"\x00"+left.Mode, right.Path+"\x00"+right.Mode)
	})
	return result, nil
}

func setupSummaryMetadataPaths(
	workspaceRoot string,
	homeDir string,
	global bool,
	includeAgents bool,
) ([]string, error) {
	base := workspaceRoot
	if global {
		base = homeDir
	}
	paths := []string{filepath.Join(base, ".productize", "catalog")}
	if includeAgents {
		paths = append(paths, filepath.Join(base, ".productize", "agents"))
	}
	result := make([]string, 0, len(paths))
	for _, path := range paths {
		display, err := setupSummaryPath(path, workspaceRoot, global)
		if err != nil {
			return nil, err
		}
		result = append(result, display)
	}
	slices.Sort(result)
	return result, nil
}

func setupAbsoluteSummaryPath(path, workspaceRoot, homeDir string, global bool) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	base := workspaceRoot
	if global {
		base = homeDir
	}
	return filepath.Join(base, path)
}

func setupSummaryPath(path, workspaceRoot string, global bool) (string, error) {
	path = filepath.Clean(path)
	if global {
		return path, nil
	}
	relative, err := filepath.Rel(workspaceRoot, path)
	if err != nil {
		return "", fmt.Errorf("make setup summary path relative: %w", err)
	}
	if relative == "." {
		return ".", nil
	}
	return filepath.ToSlash(relative), nil
}

func setupPathExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func printSetupDirectorySummary(out io.Writer, summary setupDirectorySummary, indent string) error {
	if len(summary.SelectedAgents) == 0 && len(summary.AgentSkillDirectories) == 0 &&
		len(summary.SharedProductizeMetadata) == 0 {
		return nil
	}
	if err := writeSetupSummaryLines(out, indent, "Selected agents", summary.SelectedAgents, false); err != nil {
		return err
	}
	if err := writeSetupSummaryDirectories(out, indent, summary.AgentSkillDirectories); err != nil {
		return err
	}
	if err := writeSetupSummaryLines(
		out,
		indent,
		"Shared Productize metadata",
		summary.SharedProductizeMetadata,
		false,
	); err != nil {
		return err
	}
	if err := writeSetupSummaryLines(
		out,
		indent,
		"Other agent directories modified",
		summary.OtherAgentDirectories,
		true,
	); err != nil {
		return err
	}
	_, err := fmt.Fprintf(
		out,
		"%sSkills: %d  Overwrites: %d  Method: %s  Reusable agents: %d\n",
		indent,
		summary.SkillCount,
		summary.OverwriteCount,
		summary.InstallMode,
		summary.AffectedReusableAgentCount,
	)
	return err
}

func writeSetupSummaryLines(out io.Writer, indent, title string, values []string, emptyNone bool) error {
	if _, err := fmt.Fprintln(out, indent+title+":"); err != nil {
		return err
	}
	if len(values) == 0 && emptyNone {
		_, err := fmt.Fprintln(out, indent+"  none")
		return err
	}
	for _, value := range values {
		if _, err := fmt.Fprintln(out, indent+"  "+value); err != nil {
			return err
		}
	}
	return nil
}

func writeSetupSummaryDirectories(out io.Writer, indent string, directories []setupDirectoryEntry) error {
	if _, err := fmt.Fprintln(out, indent+"Agent skill directories:"); err != nil {
		return err
	}
	for _, directory := range directories {
		if _, err := fmt.Fprintf(out, "%s  %s  %s\n", indent, directory.Path, directory.Mode); err != nil {
			return err
		}
	}
	return nil
}
