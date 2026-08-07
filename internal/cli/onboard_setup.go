package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/itseffi/productize/internal/setup"
	"github.com/spf13/cobra"
)

type onboardSetupApplyPlan struct {
	state             *setupCommandState
	resolver          setup.ResolverOptions
	catalog           setup.EffectiveCatalog
	config            setup.InstallConfig
	doctor            setupDoctorReport
	summary           setupDirectorySummary
	cleanupCommand    string
	catalogNeedsWrite bool
}

func buildOnboardSetupPlan(
	ctx context.Context,
	cmd *cobra.Command,
	root string,
	options onboardCommandOptions,
) (onboardSetupPlan, error) {
	state := newSetupCommandState()
	state.agentNames = cloneStrings(options.agentNames)
	state.global = options.global
	state.copy = options.copy
	state.allAgents = options.allAgents
	state.coreOnly = options.coreOnly
	state.noTactical = options.noTactical
	state.yes = options.yes || !options.interactive || options.format == operatorOutputFormatJSON

	resolver := currentResolverOptions()
	resolver.CWD = root
	catalog, err := state.loadCatalog(ctx, resolver)
	if err != nil {
		return onboardSetupPlan{}, fmt.Errorf("load setup catalog: %w", err)
	}
	supported, detected, err := state.loadAgents(resolver)
	if err != nil {
		return onboardSetupPlan{}, fmt.Errorf("load setup agents: %w", err)
	}
	cfg, previews, reusablePreviews, err := state.buildInstallPlan(cmd, catalog, resolver, supported, detected)
	if err != nil {
		return onboardSetupPlan{}, &onboardSelectionError{err: err}
	}
	selected, err := setup.SelectAgents(supported, cfg.AgentNames)
	if err != nil {
		return onboardSetupPlan{}, &onboardSelectionError{err: err}
	}
	doctor, err := state.buildDoctorReport(
		resolver,
		catalog,
		supported,
		detected,
		selected,
		cfg.Global,
		cfg.Mode,
	)
	if err != nil {
		return onboardSetupPlan{}, fmt.Errorf("inspect setup targets: %w", err)
	}
	summary, err := buildSetupDirectorySummary(resolver, cfg, supported, previews, reusablePreviews)
	if err != nil {
		return onboardSetupPlan{}, fmt.Errorf("summarize setup directories: %w", err)
	}
	cleanupCommand, cleanupDiagnostics := inspectOnboardSetupCleanup(resolver, catalog.Skills, cfg)
	diagnostics := append(onboardSetupDiagnostics(doctor.Warnings), cleanupDiagnostics...)
	catalogCurrent, err := onboardSetupCatalogCurrent(doctor.CatalogPath, catalog.Skills)
	if err != nil {
		return onboardSetupPlan{}, fmt.Errorf("inspect setup catalog: %w", err)
	}

	applyPlan := onboardSetupApplyPlan{
		state:             state,
		resolver:          resolver,
		catalog:           catalog,
		config:            cfg,
		doctor:            doctor,
		summary:           summary,
		cleanupCommand:    cleanupCommand,
		catalogNeedsWrite: !catalogCurrent,
	}
	step := applyPlan.step(true)
	return onboardSetupPlan{
		Step:        step,
		Diagnostics: diagnostics,
		apply:       applyPlan.apply,
	}, nil
}

func inspectOnboardSetupCleanup(
	resolver setup.ResolverOptions,
	skills []setup.Skill,
	cfg setup.InstallConfig,
) (string, []onboardDiagnostic) {
	plan, err := setup.PlanCleanup(setup.CleanupConfig{
		ResolverOptions: resolver,
		Skills:          skills,
		KeepAgentNames:  cfg.AgentNames,
		Global:          cfg.Global,
		DryRun:          true,
	})
	if err != nil {
		return "", []onboardDiagnostic{{
			Code:        "setup_cleanup_inspection_failed",
			Severity:    "info",
			Message:     err.Error(),
			Remediation: "Run productize setup cleanup separately after onboarding",
		}}
	}
	if plan.HasManagedTargets {
		return setupCleanupApplyCommand(cfg.AgentNames, cfg.Global), nil
	}
	return "", nil
}

func (p onboardSetupApplyPlan) step(preflight bool) onboardSetupStep {
	changes := setupTargetChanges(p.doctor) + boolCount(p.catalogNeedsWrite)
	overwriteTargets := setupOverwriteTargets(p.doctor)
	status := onboardStepCurrent
	switch {
	case len(overwriteTargets) > 0 && preflight:
		status = onboardStepNeedsReview
	case changes > 0 && preflight:
		status = onboardStepPlanned
	case changes > 0:
		status = onboardStepChanged
	}
	agents := make([]string, 0, len(p.doctor.SelectedAgents))
	for i := range p.doctor.SelectedAgents {
		agents = append(agents, p.doctor.SelectedAgents[i].Name)
	}
	return onboardSetupStep{
		Status:               status,
		Scope:                p.doctor.Scope,
		Mode:                 p.doctor.Mode,
		SelectedAgents:       agents,
		SkillTargets:         len(p.doctor.SkillTargets),
		ReusableAgentTargets: len(p.doctor.ReusableAgentTargets),
		Changes:              changes,
		OverwriteTargets:     overwriteTargets,
		DirectorySummary:     p.summary,
		CleanupCommand:       p.cleanupCommand,
	}
}

func (p onboardSetupApplyPlan) apply(ctx context.Context) (onboardSetupStep, error) {
	step := p.step(false)
	if err := ctx.Err(); err != nil {
		step.Status = onboardStepFailed
		return step, fmt.Errorf("apply setup: %w", err)
	}
	if err := p.installChangedSkills(); err != nil {
		step.Status = onboardStepFailed
		return step, err
	}
	if err := p.installChangedReusableAgents(); err != nil {
		step.Status = onboardStepFailed
		return step, err
	}
	if p.catalogNeedsWrite {
		if _, err := setup.WriteSkillsCatalog(p.resolver, p.config.Global, p.catalog.Skills); err != nil {
			step.Status = onboardStepFailed
			return step, fmt.Errorf("write setup skills catalog: %w", err)
		}
	}
	return step, nil
}

func (p onboardSetupApplyPlan) installChangedSkills() error {
	skillByName := make(map[string]setup.Skill, len(p.catalog.Skills))
	for i := range p.catalog.Skills {
		skillByName[p.catalog.Skills[i].Name] = p.catalog.Skills[i]
	}
	agentsBySkill := make(map[string][]string)
	for i := range p.doctor.SkillTargets {
		target := p.doctor.SkillTargets[i]
		if target.State == string(setup.VerifyStateCurrent) {
			continue
		}
		agentNames := target.AgentNames
		if len(agentNames) == 0 {
			agentNames = []string{target.AgentName}
		}
		agentsBySkill[target.Name] = append(agentsBySkill[target.Name], agentNames...)
	}
	names := sortedMapKeys(agentsBySkill)
	for _, name := range names {
		skill, ok := skillByName[name]
		if !ok {
			return fmt.Errorf("setup plan references unknown skill %q", name)
		}
		agents := agentsBySkill[name]
		sort.Strings(agents)
		agents = slices.Compact(agents)
		_, failures, err := p.state.installSkills(
			p.resolver,
			[]setup.Skill{skill},
			agents,
			p.config.Global,
			p.config.Mode,
		)
		if err != nil {
			return fmt.Errorf("install setup skill %q: %w", name, err)
		}
		if err := setupSkillFailuresError(failures); err != nil {
			return err
		}
	}
	return nil
}

func (p onboardSetupApplyPlan) installChangedReusableAgents() error {
	changed := make(map[string]struct{})
	for i := range p.doctor.ReusableAgentTargets {
		target := p.doctor.ReusableAgentTargets[i]
		if target.State != string(setup.VerifyStateCurrent) {
			changed[target.Name] = struct{}{}
		}
	}
	selected := make([]setup.ReusableAgent, 0, len(changed))
	for i := range p.catalog.ReusableAgents {
		if _, ok := changed[p.catalog.ReusableAgents[i].Name]; ok {
			selected = append(selected, p.catalog.ReusableAgents[i])
		}
	}
	if len(selected) == 0 {
		return nil
	}
	_, failures, err := p.state.installReusableAgents(setup.ReusableAgentInstallConfig{
		ResolverOptions: p.resolver,
		ReusableAgents:  selected,
		Global:          p.config.Global,
	})
	if err != nil {
		return fmt.Errorf("install reusable agents: %w", err)
	}
	return setupReusableAgentFailuresError(failures)
}

func setupSkillFailuresError(failures []setup.FailureItem) error {
	if len(failures) == 0 {
		return nil
	}
	errs := make([]error, 0, len(failures))
	for i := range failures {
		errs = append(errs, fmt.Errorf(
			"install skill %q for %q: %s",
			failures[i].Skill.Name,
			failures[i].Agent.Name,
			failures[i].Error,
		))
	}
	return errors.Join(errs...)
}

func setupReusableAgentFailuresError(failures []setup.ReusableAgentFailureItem) error {
	if len(failures) == 0 {
		return nil
	}
	errs := make([]error, 0, len(failures))
	for i := range failures {
		errs = append(errs, fmt.Errorf(
			"install reusable agent %q: %s",
			failures[i].ReusableAgent.Name,
			failures[i].Error,
		))
	}
	return errors.Join(errs...)
}

func onboardSetupCatalogCurrent(path string, skills []setup.Skill) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	var actual []setup.SkillsCatalogEntry
	if err := json.Unmarshal(data, &actual); err != nil {
		return false, nil
	}
	desired := make([]setup.SkillsCatalogEntry, 0, len(skills))
	for i := range skills {
		desired = append(desired, setup.SkillsCatalogEntry{
			Name:        skills[i].Name,
			Description: skills[i].Description,
			Directory:   skills[i].Directory,
			Tier:        setup.SkillCatalogTier(skills[i].Name),
			Origin:      skills[i].Origin,
		})
	}
	slices.SortFunc(actual, compareSkillsCatalogEntries)
	slices.SortFunc(desired, compareSkillsCatalogEntries)
	return slices.Equal(actual, desired), nil
}

func compareSkillsCatalogEntries(left, right setup.SkillsCatalogEntry) int {
	leftParts := []string{left.Name, left.Description, left.Directory, left.Tier, string(left.Origin)}
	rightParts := []string{right.Name, right.Description, right.Directory, right.Tier, string(right.Origin)}
	return strings.Compare(
		strings.Join(leftParts, "\x00"),
		strings.Join(rightParts, "\x00"),
	)
}

func setupTargetChanges(report setupDoctorReport) int {
	changes := 0
	for i := range report.SkillTargets {
		if report.SkillTargets[i].State != string(setup.VerifyStateCurrent) {
			changes++
		}
	}
	for i := range report.ReusableAgentTargets {
		if report.ReusableAgentTargets[i].State != string(setup.VerifyStateCurrent) {
			changes++
		}
	}
	return changes
}

func setupOverwriteTargets(report setupDoctorReport) []string {
	targets := make([]string, 0)
	for i := range report.SkillTargets {
		target := report.SkillTargets[i]
		if target.WillOverwrite && target.State != string(setup.VerifyStateCurrent) {
			targets = append(targets, target.TargetPath)
		}
	}
	for i := range report.ReusableAgentTargets {
		target := report.ReusableAgentTargets[i]
		if target.WillOverwrite && target.State != string(setup.VerifyStateCurrent) {
			targets = append(targets, target.TargetPath)
		}
	}
	sort.Strings(targets)
	return targets
}

func boolCount(value bool) int {
	if value {
		return 1
	}
	return 0
}

func sortedMapKeys(values map[string][]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func onboardSetupDiagnostics(warnings []string) []onboardDiagnostic {
	diagnostics := make([]onboardDiagnostic, 0, len(warnings))
	for _, warning := range warnings {
		diagnostics = append(diagnostics, onboardDiagnostic{
			Code:        "setup_catalog_conflict",
			Severity:    "info",
			Message:     warning,
			Remediation: "Inspect enabled extension setup assets if this precedence is unexpected",
		})
	}
	return diagnostics
}
