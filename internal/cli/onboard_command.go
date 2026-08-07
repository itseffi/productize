package cli

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	apicore "github.com/itseffi/productize/internal/api/core"
	core "github.com/itseffi/productize/internal/core"
	"github.com/itseffi/productize/internal/core/workspace"
	"github.com/spf13/cobra"
)

type onboardStatus string

const (
	onboardStatusReady       onboardStatus = "ready"
	onboardStatusNeedsReview onboardStatus = "needs_review"
	onboardStatusBlocked     onboardStatus = "blocked"
)

type onboardStepStatus string

const (
	onboardStepPlanned     onboardStepStatus = "planned"
	onboardStepCurrent     onboardStepStatus = "current"
	onboardStepChanged     onboardStepStatus = "changed"
	onboardStepSkipped     onboardStepStatus = "skipped"
	onboardStepNeedsReview onboardStepStatus = "needs_review"
	onboardStepFailed      onboardStepStatus = "failed"
)

type onboardCommandOptions struct {
	agentNames   []string
	allAgents    bool
	global       bool
	copy         bool
	coreOnly     bool
	noTactical   bool
	skipSetup    bool
	skipRegister bool
	name         string
	excludes     []string
	dryRun       bool
	force        bool
	yes          bool
	format       string
	interactive  bool
}

type onboardInventorySummary struct {
	Checksum               string `json:"checksum"`
	EntriesScanned         int    `json:"entries_scanned"`
	FilesDetected          int    `json:"files_detected"`
	UnitsDetected          int    `json:"units_detected"`
	CommandsDetected       int    `json:"commands_detected"`
	DocumentationDetected  int    `json:"documentation_detected"`
	AutomationDetected     int    `json:"automation_detected"`
	SectionsImported       int    `json:"sections_imported"`
	RepositoryADRsDetected int    `json:"repository_adrs_detected"`
	RepositoryADRsImported int    `json:"repository_adrs_imported"`
	UnresolvedFindings     int    `json:"unresolved_findings"`
}

type onboardDiagnostic struct {
	Code        string `json:"code"`
	Severity    string `json:"severity"`
	Path        string `json:"path,omitempty"`
	Message     string `json:"message"`
	Remediation string `json:"remediation,omitempty"`
}

type onboardNextAction struct {
	Type        string `json:"type"`
	Command     string `json:"command,omitempty"`
	Path        string `json:"path,omitempty"`
	Description string `json:"description"`
}

type onboardKnowledgeStep struct {
	Status                 onboardStepStatus `json:"status"`
	ProjectDir             string            `json:"project_dir"`
	Created                []string          `json:"created"`
	Updated                []string          `json:"updated"`
	Unchanged              []string          `json:"unchanged"`
	Protected              []string          `json:"protected"`
	SourceChecksum         string            `json:"source_checksum"`
	PromotedADRs           int               `json:"promoted_adrs"`
	PromotedMemoryItems    int               `json:"promoted_memory_items"`
	ImportedRepositoryADRs int               `json:"imported_repository_adrs"`
}

type onboardSetupStep struct {
	Status               onboardStepStatus     `json:"status"`
	Scope                string                `json:"scope,omitempty"`
	Mode                 string                `json:"mode,omitempty"`
	SelectedAgents       []string              `json:"selected_agents"`
	SkillTargets         int                   `json:"skill_targets"`
	ReusableAgentTargets int                   `json:"reusable_agent_targets"`
	Changes              int                   `json:"changes"`
	OverwriteTargets     []string              `json:"overwrite_targets"`
	DirectorySummary     setupDirectorySummary `json:"directory_summary"`
	CleanupCommand       string                `json:"cleanup_command,omitempty"`
}

type onboardRegistrationStep struct {
	Status        onboardStepStatus  `json:"status"`
	Action        string             `json:"action"`
	RequestedName string             `json:"requested_name,omitempty"`
	Created       bool               `json:"created"`
	Workspace     *apicore.Workspace `json:"workspace,omitempty"`
}

type onboardResult struct {
	SchemaVersion         int                             `json:"schema_version"`
	Status                onboardStatus                   `json:"status"`
	DryRun                bool                            `json:"dry_run"`
	WorkspaceRoot         string                          `json:"workspace_root"`
	RootResolution        workspace.ProjectRootResolution `json:"root_resolution"`
	Inventory             onboardInventorySummary         `json:"inventory"`
	Knowledge             onboardKnowledgeStep            `json:"knowledge"`
	Setup                 onboardSetupStep                `json:"setup"`
	WorkspaceRegistration onboardRegistrationStep         `json:"workspace_registration"`
	Diagnostics           []onboardDiagnostic             `json:"diagnostics"`
	NextActions           []onboardNextAction             `json:"next_actions"`
	applyCommand          string
}

type onboardSetupPlan struct {
	Step        onboardSetupStep
	Diagnostics []onboardDiagnostic
	apply       func(context.Context) (onboardSetupStep, error)
}

type onboardCommandState struct {
	options onboardCommandOptions

	resolveRoot    func(context.Context, string) (workspace.ProjectRootResolution, error)
	adopt          func(context.Context, core.ProjectAdoptionConfig) (*core.ProjectAdoptionResult, error)
	buildSetupPlan func(context.Context, *cobra.Command, string, onboardCommandOptions) (onboardSetupPlan, error)
	ensureDaemon   func(context.Context) (daemonCommandClient, error)
	isInteractive  func() bool
	confirm        func(*cobra.Command) (bool, error)
}

type onboardSelectionError struct {
	err error
}

func (e *onboardSelectionError) Error() string {
	if e == nil || e.err == nil {
		return ""
	}
	return e.err.Error()
}

func (e *onboardSelectionError) Unwrap() error {
	return e.err
}

func newOnboardCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:          "onboard",
		Short:        "Integrate Productize into an existing repository",
		SilenceUsage: true,
		Args:         cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newOnboardExistingCommand())
	return cmd
}

func newOnboardExistingCommand() *cobra.Command {
	return newOnboardExistingCommandWithState(newOnboardCommandState())
}

func newOnboardCommandState() *onboardCommandState {
	return &onboardCommandState{
		options:        onboardCommandOptions{format: operatorOutputFormatText},
		resolveRoot:    workspace.ResolveProjectRoot,
		adopt:          core.AdoptExistingProject,
		buildSetupPlan: buildOnboardSetupPlan,
		ensureDaemon: func(ctx context.Context) (daemonCommandClient, error) {
			return newCLIDaemonBootstrap().ensure(ctx)
		},
		isInteractive: isInteractiveTerminal,
		confirm:       confirmOnboarding,
	}
}

func newOnboardExistingCommandWithState(state *onboardCommandState) *cobra.Command {
	cmd := &cobra.Command{
		Use:          "existing [path]",
		Short:        "Generate knowledge, install setup assets, and register an existing repository",
		SilenceUsage: true,
		Args:         cobra.MaximumNArgs(1),
		Long: `Deterministically inspect an existing repository, generate Productize project
knowledge, install Productize setup assets for one interactively selected agent (or explicit
repeated --agent targets), and register the workspace.`,
		Example: `  productize onboard existing
  productize onboard existing ../my-app --agent codex --yes
  productize onboard existing --all-agents --yes
  productize onboard existing --skip-setup --dry-run
  productize onboard existing --agent codex --format json --yes`,
		RunE: state.run,
	}
	flags := cmd.Flags()
	flags.StringArrayVarP(&state.options.agentNames, "agent", "a", nil, "Target one agent/editor name per occurrence")
	flags.BoolVar(
		&state.options.allAgents,
		"all-agents",
		false,
		"Explicitly install to every supported agent/editor destination",
	)
	flags.BoolVarP(&state.options.global, "global", "g", false, "Install setup assets in the user scope")
	flags.BoolVar(&state.options.copy, "copy", false, "Copy setup assets instead of symlinking them")
	flags.BoolVar(&state.options.coreOnly, "core-only", false, "Install only core Productize skills")
	flags.BoolVar(&state.options.noTactical, "no-tactical", false, "Alias for --core-only")
	flags.BoolVar(&state.options.skipSetup, "skip-setup", false, "Skip Productize setup asset installation")
	flags.BoolVar(&state.options.skipRegister, "skip-register", false, "Skip daemon startup and workspace registration")
	flags.StringVar(&state.options.name, "name", "", "Operator-facing workspace name")
	flags.StringSliceVar(&state.options.excludes, "exclude", nil, "Exclude a repository path pattern (repeatable)")
	flags.BoolVar(&state.options.dryRun, "dry-run", false, "Preview onboarding without any mutations")
	flags.BoolVar(&state.options.force, "force", false, "Overwrite unmarked generated project knowledge targets")
	flags.BoolVarP(&state.options.yes, "yes", "y", false, "Skip the combined confirmation prompt")
	flags.StringVar(&state.options.format, "format", operatorOutputFormatText, "Output format: text or json")
	return cmd
}

func (s *onboardCommandState) run(cmd *cobra.Command, args []string) error {
	ctx, stop := signalCommandContext(cmd)
	defer stop()

	format, err := normalizeOperatorOutputFormat(s.options.format)
	if err != nil {
		return withExitCode(1, err)
	}
	s.options.format = format
	if err := s.validate(); err != nil {
		return withExitCode(1, err)
	}

	result, plan, err := s.preflight(ctx, cmd, explicitOnboardPath(args))
	if err != nil {
		return s.finishWithError(cmd, result, onboardPreflightExitCode(err), err)
	}
	if result.Status == onboardStatusBlocked {
		return s.finishWithError(cmd, result, 1, errors.New("onboarding preflight is blocked"))
	}
	if s.options.dryRun {
		return s.finish(cmd, result)
	}
	if !s.options.yes {
		if s.options.format == operatorOutputFormatJSON {
			return withExitCode(1, errors.New("--format json requires --yes when applying onboarding"))
		}
		if err := printOnboardPlan(cmd, result); err != nil {
			return withExitCode(2, err)
		}
		confirmed, confirmErr := s.confirm(cmd)
		if confirmErr != nil {
			return withExitCode(2, confirmErr)
		}
		if !confirmed {
			return withExitCode(1, errors.New("onboarding canceled"))
		}
	}

	if err := s.apply(ctx, result, plan); err != nil {
		return s.finishWithError(cmd, result, 2, err)
	}
	return s.finish(cmd, result)
}

func onboardPreflightExitCode(err error) int {
	var selectionErr *onboardSelectionError
	if errors.As(err, &selectionErr) {
		return 1
	}
	return 2
}

func (s *onboardCommandState) validate() error {
	interactive := s.isInteractive != nil && s.isInteractive()
	s.options.interactive = interactive
	if err := s.validateFlagCombinations(); err != nil {
		return err
	}
	return s.validateExecutionMode(interactive)
}

func (s *onboardCommandState) validateFlagCombinations() error {
	if err := validateAgentTargetFlags("--agent", s.options.agentNames, s.options.allAgents); err != nil {
		return err
	}
	switch {
	case s.options.coreOnly && s.options.noTactical:
		return errors.New("use only one of --core-only or --no-tactical")
	case s.options.skipSetup && (len(s.options.agentNames) > 0 || s.options.allAgents):
		return errors.New("--skip-setup cannot be combined with --agent or --all-agents")
	case s.options.skipSetup && (s.options.global || s.options.copy || s.options.coreOnly || s.options.noTactical):
		return errors.New("--skip-setup cannot be combined with setup-only flags")
	case s.options.skipRegister && strings.TrimSpace(s.options.name) != "":
		return errors.New("--name cannot be combined with --skip-register")
	default:
		return nil
	}
}

func (s *onboardCommandState) validateExecutionMode(interactive bool) error {
	switch {
	case !s.options.dryRun && !s.options.yes && !interactive:
		return errors.New("productize onboard existing requires an interactive terminal unless --yes is provided")
	case !s.options.skipSetup && !interactive && len(s.options.agentNames) == 0 && !s.options.allAgents:
		return errors.New("non-interactive onboarding requires --agent <name>, --all-agents, or --skip-setup")
	case s.options.format == operatorOutputFormatJSON && !s.options.skipSetup &&
		len(s.options.agentNames) == 0 && !s.options.allAgents:
		return errors.New("JSON onboarding requires --agent <name>, --all-agents, or --skip-setup")
	default:
		return nil
	}
}

func (s *onboardCommandState) preflight(
	ctx context.Context,
	cmd *cobra.Command,
	explicitPath string,
) (*onboardResult, onboardSetupPlan, error) {
	resolution, err := s.resolveRoot(ctx, explicitPath)
	if err != nil {
		result := newOnboardResult(s.options.dryRun)
		result.Status = onboardStatusBlocked
		result.Knowledge.Status = onboardStepFailed
		appendOnboardError(
			result,
			"root_resolution_failed",
			err,
			"Pass an existing repository directory and rerun onboarding",
		)
		resolutionErr := fmt.Errorf("resolve onboarding root: %w", err)
		if explicitPath != "" {
			return result, onboardSetupPlan{}, &onboardSelectionError{err: resolutionErr}
		}
		return result, onboardSetupPlan{}, resolutionErr
	}
	result := newOnboardResult(s.options.dryRun)
	result.WorkspaceRoot = resolution.Root
	result.RootResolution = resolution
	result.WorkspaceRegistration.RequestedName = strings.TrimSpace(s.options.name)

	adoption, err := s.adopt(ctx, core.ProjectAdoptionConfig{
		WorkspaceRoot: resolution.Root,
		Excludes:      cloneStrings(s.options.excludes),
		DryRun:        true,
		Force:         s.options.force,
	})
	if err != nil {
		result.Knowledge.Status = onboardStepFailed
		appendOnboardError(
			result,
			"knowledge_preflight_failed",
			err,
			"Resolve repository read errors and rerun onboarding",
		)
		result.Status = onboardStatusBlocked
		return result, onboardSetupPlan{}, fmt.Errorf("preflight project knowledge: %w", err)
	}
	applyAdoptionResult(result, adoption, true)

	setupPlan := onboardSetupPlan{Step: skippedOnboardSetupStep()}
	if !s.options.skipSetup {
		setupPlan, err = s.buildSetupPlan(ctx, cmd, resolution.Root, s.options)
		if err != nil {
			result.Setup.Status = onboardStepFailed
			appendOnboardError(
				result,
				"setup_preflight_failed",
				err,
				"Correct the setup selection and rerun onboarding",
			)
			result.Status = onboardStatusBlocked
			return result, onboardSetupPlan{}, fmt.Errorf("preflight setup: %w", err)
		}
	}
	result.Setup = setupPlan.Step
	for i := range setupPlan.Diagnostics {
		appendOnboardDiagnostic(result, setupPlan.Diagnostics[i])
	}
	if s.options.skipRegister {
		result.WorkspaceRegistration.Status = onboardStepSkipped
		result.WorkspaceRegistration.Action = "skip"
	}
	result.applyCommand = buildOnboardApplyCommand(result, s.options)
	finalizeOnboardResult(result)
	return result, setupPlan, nil
}

func (s *onboardCommandState) apply(
	ctx context.Context,
	result *onboardResult,
	setupPlan onboardSetupPlan,
) error {
	adoption, err := s.adopt(ctx, core.ProjectAdoptionConfig{
		WorkspaceRoot: result.WorkspaceRoot,
		Excludes:      cloneStrings(s.options.excludes),
		DryRun:        false,
		Force:         s.options.force,
	})
	if err != nil {
		result.Knowledge.Status = onboardStepFailed
		appendOnboardError(result, "knowledge_apply_failed", err, "Resolve the filesystem error and rerun onboarding")
		result.Status = onboardStatusBlocked
		return fmt.Errorf("apply project knowledge: %w", err)
	}
	applyAdoptionResult(result, adoption, false)

	if !s.options.skipSetup {
		step, setupErr := setupPlan.apply(ctx)
		result.Setup = step
		if setupErr != nil {
			result.Setup.Status = onboardStepFailed
			appendOnboardError(
				result,
				"setup_apply_failed",
				setupErr,
				"Resolve setup target errors and rerun onboarding",
			)
			result.Status = onboardStatusBlocked
			return fmt.Errorf("apply setup: %w", setupErr)
		}
	}
	if !s.options.skipRegister {
		if err := s.registerWorkspace(ctx, result); err != nil {
			return err
		}
	}
	finalizeOnboardResult(result)
	return nil
}

func (s *onboardCommandState) registerWorkspace(ctx context.Context, result *onboardResult) error {
	client, err := s.ensureDaemon(ctx)
	if err != nil {
		result.WorkspaceRegistration.Status = onboardStepFailed
		appendOnboardError(result, "workspace_registration_failed", err, "Start the daemon and rerun onboarding")
		result.Status = onboardStatusBlocked
		return fmt.Errorf("start daemon for workspace registration: %w", err)
	}
	registered, err := client.RegisterWorkspace(ctx, result.WorkspaceRoot, strings.TrimSpace(s.options.name))
	if err != nil {
		result.WorkspaceRegistration.Status = onboardStepFailed
		appendOnboardError(result, "workspace_registration_failed", err, "Check daemon health and rerun onboarding")
		result.Status = onboardStatusBlocked
		return fmt.Errorf("register workspace: %w", err)
	}
	result.WorkspaceRegistration.Created = registered.Created
	result.WorkspaceRegistration.Workspace = &registered.Workspace
	result.WorkspaceRegistration.Status = onboardStepCurrent
	if registered.Created {
		result.WorkspaceRegistration.Status = onboardStepChanged
	}
	return nil
}

func (s *onboardCommandState) finish(cmd *cobra.Command, result *onboardResult) error {
	finalizeOnboardResult(result)
	if err := writeOnboardOutput(cmd, s.options.format, result); err != nil {
		return withExitCode(2, err)
	}
	if result.Status == onboardStatusNeedsReview && !result.DryRun {
		silenceOnboardJSONError(cmd, s.options.format)
		return withExitCode(1, errors.New("onboarding completed and requires review"))
	}
	return nil
}

func (s *onboardCommandState) finishWithError(
	cmd *cobra.Command,
	result *onboardResult,
	code int,
	err error,
) error {
	finalizeOnboardResult(result)
	if writeErr := writeOnboardOutput(cmd, s.options.format, result); writeErr != nil {
		return withExitCode(2, errors.Join(err, writeErr))
	}
	silenceOnboardJSONError(cmd, s.options.format)
	return withExitCode(code, err)
}

func silenceOnboardJSONError(cmd *cobra.Command, format string) {
	if format == operatorOutputFormatJSON {
		cmd.Root().SilenceErrors = true
	}
}

func newOnboardResult(dryRun bool) *onboardResult {
	return &onboardResult{
		SchemaVersion: 1,
		Status:        onboardStatusReady,
		DryRun:        dryRun,
		Knowledge: onboardKnowledgeStep{
			Status:    onboardStepPlanned,
			Created:   []string{},
			Updated:   []string{},
			Unchanged: []string{},
			Protected: []string{},
		},
		Setup: skippedOnboardSetupStep(),
		WorkspaceRegistration: onboardRegistrationStep{
			Status: onboardStepPlanned,
			Action: "ensure_registered",
		},
		Diagnostics: []onboardDiagnostic{},
		NextActions: []onboardNextAction{},
	}
}

func skippedOnboardSetupStep() onboardSetupStep {
	return onboardSetupStep{Status: onboardStepSkipped, SelectedAgents: []string{}, OverwriteTargets: []string{}}
}

func explicitOnboardPath(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

func applyAdoptionResult(result *onboardResult, adoption *core.ProjectAdoptionResult, preflight bool) {
	if adoption == nil {
		return
	}
	result.Inventory = onboardInventorySummary{
		Checksum:               adoption.Inventory.Checksum,
		EntriesScanned:         adoption.Inventory.EntriesScanned,
		FilesDetected:          adoption.Inventory.FilesDetected,
		UnitsDetected:          adoption.Inventory.UnitsDetected,
		CommandsDetected:       adoption.Inventory.CommandsDetected,
		DocumentationDetected:  adoption.Inventory.DocumentationDetected,
		AutomationDetected:     adoption.Inventory.AutomationDetected,
		SectionsImported:       adoption.Inventory.SectionsImported,
		RepositoryADRsDetected: adoption.Inventory.RepositoryADRsDetected,
		RepositoryADRsImported: adoption.Inventory.RepositoryADRsImported,
		UnresolvedFindings:     adoption.Inventory.UnresolvedFindings,
	}
	result.Knowledge = onboardKnowledgeStep{
		Status:                 adoptionStepStatus(adoption, preflight),
		ProjectDir:             adoption.ProjectDir,
		Created:                cloneStrings(adoption.Created),
		Updated:                cloneStrings(adoption.Updated),
		Unchanged:              cloneStrings(adoption.Unchanged),
		Protected:              cloneStrings(adoption.Skipped),
		SourceChecksum:         adoption.SourceChecksum,
		PromotedADRs:           adoption.PromotedADRs,
		PromotedMemoryItems:    adoption.PromotedMemoryItems,
		ImportedRepositoryADRs: adoption.ImportedRepositoryADRs,
	}
	for i := range adoption.Diagnostics {
		diagnostic := adoption.Diagnostics[i]
		appendOnboardDiagnostic(result, onboardDiagnostic{
			Code:        diagnostic.Code,
			Severity:    diagnostic.Severity,
			Path:        diagnostic.Path,
			Message:     diagnostic.Message,
			Remediation: diagnostic.Remediation,
		})
	}
	for _, warning := range adoption.Warnings {
		if onboardDiagnosticMessageExists(result.Diagnostics, warning) {
			continue
		}
		appendOnboardDiagnostic(result, onboardDiagnostic{
			Code:        "project_knowledge_warning",
			Severity:    "warning",
			Message:     warning,
			Remediation: "Review the source file and rerun onboarding",
		})
	}
	for _, path := range adoption.Skipped {
		appendOnboardDiagnostic(result, onboardDiagnostic{
			Code:        "project_knowledge_protected",
			Severity:    "error",
			Path:        path,
			Message:     "Project knowledge target is not managed by Productize",
			Remediation: "Move the file, add the Productize ownership marker, or rerun with --force",
		})
	}
	if len(adoption.Skipped) > 0 {
		result.Status = onboardStatusBlocked
	}
}

func onboardDiagnosticMessageExists(diagnostics []onboardDiagnostic, message string) bool {
	for i := range diagnostics {
		if diagnostics[i].Message == message {
			return true
		}
	}
	return false
}

func adoptionStepStatus(adoption *core.ProjectAdoptionResult, preflight bool) onboardStepStatus {
	switch {
	case len(adoption.Skipped) > 0:
		return onboardStepFailed
	case adoption.Degraded:
		return onboardStepNeedsReview
	case len(adoption.Created)+len(adoption.Updated) > 0 && preflight:
		return onboardStepPlanned
	case len(adoption.Created)+len(adoption.Updated) > 0:
		return onboardStepChanged
	default:
		return onboardStepCurrent
	}
}

func appendOnboardError(result *onboardResult, code string, err error, remediation string) {
	appendOnboardDiagnostic(result, onboardDiagnostic{
		Code:        code,
		Severity:    "error",
		Message:     err.Error(),
		Remediation: remediation,
	})
}

func appendOnboardDiagnostic(result *onboardResult, diagnostic onboardDiagnostic) {
	for i := range result.Diagnostics {
		existing := result.Diagnostics[i]
		if existing.Code == diagnostic.Code &&
			existing.Path == diagnostic.Path &&
			existing.Message == diagnostic.Message {
			return
		}
	}
	result.Diagnostics = append(result.Diagnostics, diagnostic)
}

func finalizeOnboardResult(result *onboardResult) {
	sort.Strings(result.Knowledge.Created)
	sort.Strings(result.Knowledge.Updated)
	sort.Strings(result.Knowledge.Unchanged)
	sort.Strings(result.Knowledge.Protected)
	sort.Strings(result.Setup.SelectedAgents)
	sort.Strings(result.Setup.OverwriteTargets)
	sort.Slice(result.Diagnostics, func(i, j int) bool {
		left := result.Diagnostics[i]
		right := result.Diagnostics[j]
		return strings.Join([]string{left.Code, left.Path, left.Message, left.Severity, left.Remediation}, "\x00") <
			strings.Join([]string{right.Code, right.Path, right.Message, right.Severity, right.Remediation}, "\x00")
	})
	if result.Status != onboardStatusBlocked {
		result.Status = reviewStatus(result)
	}
	result.NextActions = nextOnboardActions(result)
}

func reviewStatus(result *onboardResult) onboardStatus {
	if result.Inventory.UnresolvedFindings > 0 ||
		result.Knowledge.Status == onboardStepNeedsReview ||
		result.Setup.Status == onboardStepNeedsReview {
		return onboardStatusNeedsReview
	}
	for i := range result.Diagnostics {
		if result.Diagnostics[i].Severity == "warning" || result.Diagnostics[i].Severity == "error" {
			return onboardStatusNeedsReview
		}
	}
	return onboardStatusReady
}

func nextOnboardActions(result *onboardResult) []onboardNextAction {
	if result.Status == onboardStatusReady && !result.DryRun {
		actions := []onboardNextAction{{
			Type:        "skill",
			Command:     "/create-prd <feature>",
			Description: "Create the first Productize PRD",
		}}
		if result.Setup.CleanupCommand != "" {
			actions = append(actions, onboardNextAction{
				Type:        "command",
				Command:     result.Setup.CleanupCommand,
				Description: "Optionally remove old Productize-managed agent targets",
			})
		}
		return actions
	}
	if result.Status == onboardStatusReady {
		return []onboardNextAction{{
			Type:        "command",
			Command:     result.applyCommand,
			Description: "Apply the feasible onboarding plan",
		}}
	}
	actions := make([]onboardNextAction, 0, len(result.Setup.OverwriteTargets)+len(result.Diagnostics))
	for _, target := range result.Setup.OverwriteTargets {
		actions = append(actions, onboardNextAction{
			Type:        "edit",
			Path:        target,
			Description: "Review the drifted setup target before allowing Productize to replace it",
		})
	}
	for i := range result.Diagnostics {
		diagnostic := result.Diagnostics[i]
		if diagnostic.Remediation == "" {
			continue
		}
		action := onboardNextAction{
			Type:        "edit",
			Path:        diagnostic.Path,
			Description: diagnostic.Remediation,
		}
		if diagnostic.Path == "" {
			if onboardDiagnosticUsesProjectKnowledgeConfig(diagnostic.Code) {
				action.Path = ".productize/config.toml"
			} else {
				action.Type = "command"
				action.Command = result.applyCommand
				if action.Command == "" {
					action.Command = "productize onboard existing"
				}
			}
		}
		actions = append(actions, action)
	}
	if !result.DryRun && result.Setup.CleanupCommand != "" &&
		result.Setup.Status != onboardStepFailed && result.Setup.Status != onboardStepSkipped {
		actions = append(actions, onboardNextAction{
			Type:        "command",
			Command:     result.Setup.CleanupCommand,
			Description: "Optionally remove old Productize-managed agent targets",
		})
	}
	sort.Slice(actions, func(i, j int) bool {
		left := strings.Join(
			[]string{actions[i].Type, actions[i].Path, actions[i].Command, actions[i].Description},
			"\x00",
		)
		right := strings.Join(
			[]string{actions[j].Type, actions[j].Path, actions[j].Command, actions[j].Description},
			"\x00",
		)
		return left < right
	})
	return actions
}

func onboardDiagnosticUsesProjectKnowledgeConfig(code string) bool {
	switch code {
	case "inventory_entry_limit_reached", "invalid_exclude_pattern", "generated_document_truncated":
		return true
	default:
		return false
	}
}

func buildOnboardApplyCommand(result *onboardResult, options onboardCommandOptions) string {
	args := []string{"productize", "onboard", "existing", shellQuoteOnboardArgument(result.WorkspaceRoot)}
	agents := cloneStrings(options.agentNames)
	if len(agents) == 0 && !options.allAgents && !options.skipSetup {
		agents = cloneStrings(result.Setup.SelectedAgents)
	}
	sort.Strings(agents)
	for _, agentName := range agents {
		args = append(args, "--agent", shellQuoteOnboardArgument(agentName))
	}
	if options.allAgents {
		args = append(args, "--all-agents")
	}
	args = appendOnboardSetupFlags(args, options)
	if options.skipRegister {
		args = append(args, "--skip-register")
	}
	if name := strings.TrimSpace(options.name); name != "" {
		args = append(args, "--name", shellQuoteOnboardArgument(name))
	}
	excludes := cloneStrings(options.excludes)
	sort.Strings(excludes)
	for _, exclude := range excludes {
		args = append(args, "--exclude", shellQuoteOnboardArgument(exclude))
	}
	if options.force {
		args = append(args, "--force")
	}
	if options.format != operatorOutputFormatText {
		args = append(args, "--format", options.format)
	}
	args = append(args, "--yes")
	return strings.Join(args, " ")
}

func appendOnboardSetupFlags(args []string, options onboardCommandOptions) []string {
	if options.global {
		args = append(args, "--global")
	}
	if options.copy {
		args = append(args, "--copy")
	}
	if options.coreOnly {
		args = append(args, "--core-only")
	}
	if options.noTactical {
		args = append(args, "--no-tactical")
	}
	if options.skipSetup {
		args = append(args, "--skip-setup")
	}
	return args
}

func shellQuoteOnboardArgument(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func cloneStrings(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	return append([]string(nil), values...)
}

func confirmOnboarding(cmd *cobra.Command) (bool, error) {
	confirmed, err := newPromptSession(cmd).confirm("Apply this onboarding plan?", "", false)
	if err != nil {
		return false, fmt.Errorf("confirm onboarding: %w", err)
	}
	return confirmed, nil
}
