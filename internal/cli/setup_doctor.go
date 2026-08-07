package cli

import (
	"fmt"
	"io"
	"path/filepath"

	"github.com/itseffi/productize/internal/setup"
	"github.com/spf13/cobra"
)

type setupDoctorReport struct {
	Scope                string                     `json:"scope"`
	Mode                 string                     `json:"mode"`
	CatalogPath          string                     `json:"catalog_path"`
	SupportedAgents      []setupDoctorAgent         `json:"supported_agents"`
	DetectedAgents       []setupDoctorAgent         `json:"detected_agents"`
	SelectedAgents       []setupDoctorAgent         `json:"selected_agents"`
	SkillTargets         []setupDoctorSkillTarget   `json:"skill_targets"`
	ReusableAgentTargets []setupDoctorReusableAgent `json:"reusable_agent_targets"`
	Warnings             []string                   `json:"warnings"`
}

type setupDoctorAgent struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Detected    bool   `json:"detected"`
	ProjectRoot string `json:"project_root"`
	GlobalRoot  string `json:"global_root"`
}

type setupDoctorSkillTarget struct {
	Name          string   `json:"name"`
	Origin        string   `json:"origin"`
	Agent         string   `json:"agent"`
	AgentName     string   `json:"agent_name"`
	AgentNames    []string `json:"agent_names"`
	Scope         string   `json:"scope"`
	Mode          string   `json:"mode"`
	State         string   `json:"state"`
	TargetPath    string   `json:"target_path"`
	CanonicalPath string   `json:"canonical_path,omitempty"`
	WillOverwrite bool     `json:"will_overwrite"`
}

type setupDoctorReusableAgent struct {
	Name          string `json:"name"`
	Origin        string `json:"origin"`
	Scope         string `json:"scope"`
	State         string `json:"state"`
	TargetPath    string `json:"target_path"`
	ResolvedPath  string `json:"resolved_path,omitempty"`
	WillOverwrite bool   `json:"will_overwrite"`
}

func (s *setupCommandState) runDoctor(
	cmd *cobra.Command,
	resolver setup.ResolverOptions,
	catalog setup.EffectiveCatalog,
) error {
	format, err := normalizeOperatorOutputFormat(s.format)
	if err != nil {
		return err
	}

	supportedAgents, detectedAgents, err := s.loadAgents(resolver)
	if err != nil {
		return err
	}
	selectedAgents, err := s.resolveDoctorAgents(supportedAgents, detectedAgents)
	if err != nil {
		return err
	}
	globalScope := s.global
	mode, err := s.resolveDoctorInstallMode(supportedAgents, selectedAgents, globalScope)
	if err != nil {
		return err
	}
	report, err := s.buildDoctorReport(
		resolver,
		catalog,
		supportedAgents,
		detectedAgents,
		selectedAgents,
		globalScope,
		mode,
	)
	if err != nil {
		return err
	}

	if format == operatorOutputFormatJSON {
		return writeOperatorJSON(cmd.OutOrStdout(), report)
	}

	printSetupDoctorReport(cmd, report)
	return nil
}

func (s *setupCommandState) resolveDoctorAgents(
	supported []setup.Agent,
	detected []setup.Agent,
) ([]setup.Agent, error) {
	switch {
	case len(s.agentNames) > 0:
		return setup.SelectAgents(supported, s.agentNames)
	case s.allAgents:
		return append([]setup.Agent(nil), supported...), nil
	default:
		return append([]setup.Agent(nil), detected...), nil
	}
}

func (s *setupCommandState) resolveDoctorInstallMode(
	supportedAgents []setup.Agent,
	selectedAgents []setup.Agent,
	global bool,
) (setup.InstallMode, error) {
	if s.copy {
		return setup.InstallModeCopy, nil
	}
	if len(selectedAgents) == 0 {
		return setup.InstallModeCopy, nil
	}

	names := make([]string, 0, len(selectedAgents))
	for i := range selectedAgents {
		names = append(names, selectedAgents[i].Name)
	}
	selected, err := setup.SelectAgents(supportedAgents, names)
	if err != nil {
		return "", err
	}
	roots := make(map[string]struct{}, len(selected))
	for i := range selected {
		root := selected[i].ProjectRootDir
		if global {
			root = selected[i].GlobalRootDir
		}
		if selected[i].Universal {
			root = universalAgentSkillTargetDir
		}
		roots[root] = struct{}{}
	}
	if len(roots) <= 1 {
		return setup.InstallModeCopy, nil
	}
	return setup.InstallModeSymlink, nil
}

func (s *setupCommandState) buildDoctorReport(
	resolver setup.ResolverOptions,
	catalog setup.EffectiveCatalog,
	supportedAgents []setup.Agent,
	detectedAgents []setup.Agent,
	selectedAgents []setup.Agent,
	global bool,
	mode setup.InstallMode,
) (setupDoctorReport, error) {
	catalogPath, err := setupCatalogPath(resolver, global)
	if err != nil {
		return setupDoctorReport{}, err
	}
	scope := scopeLabel(global)
	report := setupDoctorReport{
		Scope:           scope,
		Mode:            string(mode),
		CatalogPath:     catalogPath,
		SupportedAgents: doctorAgents(supportedAgents),
		DetectedAgents:  doctorAgents(detectedAgents),
		SelectedAgents:  doctorAgents(selectedAgents),
		Warnings:        setupDoctorWarnings(catalog.Conflicts),
	}
	if len(selectedAgents) == 0 {
		report.Warnings = append(
			report.Warnings,
			"no setup target selected; pass --agent <name> or --all-agents to inspect install targets",
		)
		return report, nil
	}

	selectedSkillNames := s.resolveSkillSelection(catalog.Skills)
	selectedSkills, err := setup.SelectSkills(catalog.Skills, selectedSkillNames)
	if err != nil {
		return setupDoctorReport{}, err
	}
	selectedAgentNames := agentNames(selectedAgents)
	previews, err := s.previewSkills(resolver, selectedSkills, selectedAgentNames, global, mode)
	if err != nil {
		return setupDoctorReport{}, err
	}
	statuses, err := setupDoctorSkillStatuses(resolver, selectedSkills, selectedAgentNames, global)
	if err != nil {
		return setupDoctorReport{}, err
	}
	report.SkillTargets = mergeSetupDoctorSkillTargets(previews, statuses, scope, mode)

	reusableAgentPreviews, err := s.previewReusableAgents(setup.ReusableAgentInstallConfig{
		ResolverOptions: resolver,
		ReusableAgents:  catalog.ReusableAgents,
		Global:          global,
	})
	if err != nil {
		return setupDoctorReport{}, err
	}
	reusableAgentStatus, err := setup.VerifyReusableAgents(setup.ReusableAgentVerifyConfig{
		ResolverOptions: resolver,
		ReusableAgents:  catalog.ReusableAgents,
		ScopeHint:       installScope(global),
	})
	if err != nil {
		return setupDoctorReport{}, err
	}
	report.ReusableAgentTargets = mergeSetupDoctorReusableAgents(reusableAgentPreviews, reusableAgentStatus, scope)
	return report, nil
}

func setupCatalogPath(resolver setup.ResolverOptions, global bool) (string, error) {
	workspaceRoot, homeDir, err := resolveSetupAssetRoots(resolver)
	if err != nil {
		return "", err
	}
	root := filepath.Join(workspaceRoot, ".productize", "catalog")
	if global {
		root = filepath.Join(homeDir, ".productize", "catalog")
	}
	return filepath.Join(root, "skills.json"), nil
}

func installScope(global bool) setup.InstallScope {
	if global {
		return setup.InstallScopeGlobal
	}
	return setup.InstallScopeProject
}

func doctorAgents(agents []setup.Agent) []setupDoctorAgent {
	result := make([]setupDoctorAgent, 0, len(agents))
	for i := range agents {
		result = append(result, setupDoctorAgent{
			Name:        agents[i].Name,
			DisplayName: agents[i].DisplayName,
			Detected:    agents[i].Detected,
			ProjectRoot: agents[i].ProjectRootDir,
			GlobalRoot:  agents[i].GlobalRootDir,
		})
	}
	return result
}

func setupDoctorWarnings(conflicts []setup.CatalogConflict) []string {
	warnings := make([]string, 0, len(conflicts))
	for i := range conflicts {
		warnings = append(warnings, formatSetupCatalogConflict(conflicts[i]))
	}
	return warnings
}

type setupDoctorSkillStatus struct {
	state string
	scope string
	mode  string
}

func setupDoctorSkillStatuses(
	resolver setup.ResolverOptions,
	selectedSkills []setup.Skill,
	selectedAgentNames []string,
	global bool,
) (map[string]setupDoctorSkillStatus, error) {
	statuses := make(map[string]setupDoctorSkillStatus)
	bundledNames := selectedSkillNamesByOrigin(selectedSkills, setup.AssetOriginBundled)
	extensionPacks := setup.ExtensionSkillPackSources(selectedSkills)
	scope := installScope(global)

	for _, agentName := range selectedAgentNames {
		if len(bundledNames) > 0 {
			result, err := setup.VerifyBundledSkills(setup.VerifyConfig{
				ResolverOptions: resolver,
				AgentName:       agentName,
				SkillNames:      bundledNames,
				ScopeHint:       scope,
			})
			if err != nil {
				return nil, err
			}
			for i := range result.Skills {
				statuses[setupDoctorSkillKey(agentName, result.Skills[i].Skill.Name)] = setupDoctorSkillStatus{
					state: string(result.Skills[i].State),
					scope: string(result.Scope),
					mode:  string(result.Mode),
				}
			}
		}
		if len(extensionPacks) == 0 {
			continue
		}
		result, err := setup.VerifyExtensionSkillPacks(setup.ExtensionVerifyConfig{
			ResolverOptions: resolver,
			Packs:           extensionPacks,
			AgentName:       agentName,
			ScopeHint:       scope,
		})
		if err != nil {
			return nil, err
		}
		for i := range result.Skills {
			statuses[setupDoctorSkillKey(agentName, result.Skills[i].Skill.Name)] = setupDoctorSkillStatus{
				state: string(result.Skills[i].State),
				scope: string(result.Scope),
				mode:  string(result.Mode),
			}
		}
	}
	return statuses, nil
}

func selectedSkillNamesByOrigin(skills []setup.Skill, origin setup.AssetOrigin) []string {
	names := make([]string, 0, len(skills))
	for i := range skills {
		if skills[i].Origin != origin {
			continue
		}
		names = append(names, skills[i].Name)
	}
	return names
}

func setupDoctorSkillKey(agentName, skillName string) string {
	return agentName + "\x00" + skillName
}

func mergeSetupDoctorSkillTargets(
	previews []setup.PreviewItem,
	statuses map[string]setupDoctorSkillStatus,
	scope string,
	mode setup.InstallMode,
) []setupDoctorSkillTarget {
	targets := make([]setupDoctorSkillTarget, 0, len(previews))
	for i := range previews {
		preview := &previews[i]
		status := statuses[setupDoctorSkillKey(preview.Agent.Name, preview.Skill.Name)]
		if status.state == "" {
			status = setupDoctorSkillStatus{
				state: string(setup.VerifyStateMissing),
				scope: scope,
				mode:  string(mode),
			}
		}
		targets = append(targets, setupDoctorSkillTarget{
			Name:          preview.Skill.Name,
			Origin:        string(preview.Skill.Origin),
			Agent:         preview.Agent.DisplayName,
			AgentName:     preview.Agent.Name,
			AgentNames:    append([]string(nil), preview.AgentNames...),
			Scope:         status.scope,
			Mode:          status.mode,
			State:         status.state,
			TargetPath:    preview.TargetPath,
			CanonicalPath: preview.CanonicalPath,
			WillOverwrite: preview.WillOverwrite,
		})
	}
	return targets
}

func mergeSetupDoctorReusableAgents(
	previews []setup.ReusableAgentPreviewItem,
	status setup.ReusableAgentVerifyResult,
	scope string,
) []setupDoctorReusableAgent {
	statusByName := make(map[string]setup.VerifiedReusableAgent, len(status.Agents))
	for i := range status.Agents {
		statusByName[status.Agents[i].ReusableAgent.Name] = status.Agents[i]
	}
	targets := make([]setupDoctorReusableAgent, 0, len(previews))
	for i := range previews {
		preview := &previews[i]
		verified := statusByName[preview.ReusableAgent.Name]
		state := string(verified.State)
		if state == "" {
			state = string(setup.VerifyStateMissing)
		}
		targetScope := string(status.Scope)
		if targetScope == "" {
			targetScope = scope
		}
		targets = append(targets, setupDoctorReusableAgent{
			Name:          preview.ReusableAgent.Name,
			Origin:        string(preview.ReusableAgent.Origin),
			Scope:         targetScope,
			State:         state,
			TargetPath:    preview.TargetPath,
			ResolvedPath:  verified.ResolvedPath,
			WillOverwrite: preview.WillOverwrite,
		})
	}
	return targets
}

func printSetupDoctorReport(cmd *cobra.Command, report setupDoctorReport) {
	styles := newCLIChromeStyles()
	w := cmd.OutOrStdout()
	cwd, homeDir := displayRoots()

	fmt.Fprintln(w, styles.sectionTitle.Render("Setup Doctor"))
	fmt.Fprintf(w, "  %s  %s\n", styles.label.Render("Scope "), styles.value.Render(report.Scope))
	fmt.Fprintf(w, "  %s  %s\n", styles.label.Render("Method"), styles.value.Render(report.Mode))
	fmt.Fprintf(
		w,
		"  %s  %s\n",
		styles.label.Render("Catalog"),
		styles.path.Render(shortenPath(report.CatalogPath, cwd, homeDir)),
	)
	printSetupDoctorAgents(w, styles, "Detected Agents", report.DetectedAgents)
	printSetupDoctorAgents(w, styles, "Selected Agents", report.SelectedAgents)
	printSetupDoctorSkillTargets(w, styles, report.SkillTargets, cwd, homeDir)
	printSetupDoctorReusableAgentTargets(w, styles, report.ReusableAgentTargets, cwd, homeDir)
	if len(report.Warnings) == 0 {
		return
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, styles.sectionTitle.Render("Warnings"))
	for i := range report.Warnings {
		fmt.Fprintf(w, "  %s  %s\n", styles.warn.Render("!"), report.Warnings[i])
	}
}

func printSetupDoctorAgents(
	w io.Writer,
	styles cliChromeStyles,
	title string,
	agents []setupDoctorAgent,
) {
	fmt.Fprintln(w)
	fmt.Fprintln(w, styles.sectionTitle.Render(title))
	if len(agents) == 0 {
		fmt.Fprintln(w, "  none")
		return
	}
	for i := range agents {
		fmt.Fprintf(w, "  %s  %s\n", styles.agent.Render(agents[i].Name), agents[i].DisplayName)
	}
}

func printSetupDoctorSkillTargets(
	w io.Writer,
	styles cliChromeStyles,
	targets []setupDoctorSkillTarget,
	cwd, homeDir string,
) {
	fmt.Fprintln(w)
	fmt.Fprintln(w, styles.sectionTitle.Render("Skill Install Targets"))
	if len(targets) == 0 {
		fmt.Fprintln(w, "  none")
		return
	}
	for i := range targets {
		target := &targets[i]
		fmt.Fprintf(
			w,
			"  %s -> %s  %s  [%s]\n",
			styles.skill.Render(target.Name),
			styles.agent.Render(target.AgentName),
			styles.path.Render(shortenPath(target.TargetPath, cwd, homeDir)),
			target.State,
		)
	}
}

func printSetupDoctorReusableAgentTargets(
	w io.Writer,
	styles cliChromeStyles,
	targets []setupDoctorReusableAgent,
	cwd, homeDir string,
) {
	fmt.Fprintln(w)
	fmt.Fprintln(w, styles.sectionTitle.Render("Reusable Agent Targets"))
	if len(targets) == 0 {
		fmt.Fprintln(w, "  none")
		return
	}
	for i := range targets {
		target := &targets[i]
		fmt.Fprintf(
			w,
			"  %s  %s  [%s]\n",
			styles.agent.Render(target.Name),
			styles.path.Render(shortenPath(target.TargetPath, cwd, homeDir)),
			target.State,
		)
	}
}
