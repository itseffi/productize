package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/itseffi/productize/internal/setup"
	"github.com/spf13/cobra"
)

type setupCleanupStatus string

const (
	setupCleanupStatusReady       setupCleanupStatus = "ready"
	setupCleanupStatusNeedsReview setupCleanupStatus = "needs_review"
	setupCleanupStatusBlocked     setupCleanupStatus = "blocked"
)

type setupCleanupDiagnostic struct {
	Code        string `json:"code"`
	Severity    string `json:"severity"`
	Path        string `json:"path,omitempty"`
	Message     string `json:"message"`
	Remediation string `json:"remediation,omitempty"`
}

type setupCleanupNextAction struct {
	Type        string `json:"type"`
	Command     string `json:"command,omitempty"`
	Path        string `json:"path,omitempty"`
	Description string `json:"description"`
}

type setupCleanupResult struct {
	SchemaVersion       int                      `json:"schema_version"`
	Status              setupCleanupStatus       `json:"status"`
	DryRun              bool                     `json:"dry_run"`
	Scope               string                   `json:"scope"`
	KeepAgents          []string                 `json:"keep_agents"`
	RetainedDirectories []string                 `json:"retained_directories"`
	RemovalCandidates   []setup.CleanupCandidate `json:"removal_candidates"`
	Removed             []setup.CleanupCandidate `json:"removed"`
	Skipped             []setup.CleanupSkipped   `json:"skipped"`
	Diagnostics         []setupCleanupDiagnostic `json:"diagnostics"`
	NextActions         []setupCleanupNextAction `json:"next_actions"`
}

type setupCleanupCommandState struct {
	keepAgentNames []string
	global         bool
	dryRun         bool
	yes            bool
	format         string

	loadCatalog   func(context.Context, setup.ResolverOptions) (setup.EffectiveCatalog, error)
	listAgents    func(setup.ResolverOptions) ([]setup.Agent, error)
	detectAgents  func(setup.ResolverOptions) ([]setup.Agent, error)
	planCleanup   func(setup.CleanupConfig) (setup.CleanupPlan, error)
	applyCleanup  func(context.Context, setup.CleanupPlan) (setup.CleanupApplyResult, error)
	isInteractive func() bool
}

type preparedSetupCleanup struct {
	resolver setup.ResolverOptions
	plan     setup.CleanupPlan
	result   setupCleanupResult
}

func newSetupCleanupCommand() *cobra.Command {
	state := newSetupCleanupCommandState()
	cmd := &cobra.Command{
		Use:          "cleanup",
		Short:        "Remove old Productize-managed agent skill installations safely",
		SilenceUsage: true,
		Args:         cobra.NoArgs,
		Long: `Inspect every non-retained agent skill directory and remove only Productize-managed
symlinks or byte-identical copies. Drifted, unknown, and user-owned content is preserved for review.`,
		Example: `  productize setup cleanup --keep-agent opencode
  productize setup cleanup --keep-agent codex --keep-agent claude-code --yes
  productize setup cleanup --keep-agent codex --dry-run --format json`,
		RunE: state.run,
	}
	flags := cmd.Flags()
	flags.StringArrayVar(&state.keepAgentNames, "keep-agent", nil, "Agent target to retain (repeatable)")
	flags.BoolVarP(&state.global, "global", "g", false, "Clean user-scoped agent skill directories")
	flags.BoolVar(&state.dryRun, "dry-run", false, "Preview cleanup without removing files")
	flags.BoolVarP(&state.yes, "yes", "y", false, "Skip the cleanup confirmation prompt")
	flags.StringVar(&state.format, "format", operatorOutputFormatText, "Output format: text or json")
	return cmd
}

func newSetupCleanupCommandState() *setupCleanupCommandState {
	return &setupCleanupCommandState{
		format:        operatorOutputFormatText,
		loadCatalog:   loadEffectiveSetupCatalog,
		listAgents:    setup.SupportedAgents,
		detectAgents:  setup.DetectInstalledAgents,
		planCleanup:   setup.PlanCleanup,
		applyCleanup:  setup.ApplyCleanup,
		isInteractive: isInteractiveTerminal,
	}
}

func (s *setupCleanupCommandState) run(cmd *cobra.Command, _ []string) error {
	ctx, stop := signalCommandContext(cmd)
	defer stop()
	format, err := s.validateInvocation()
	if err != nil {
		return err
	}
	prepared, err := s.prepareCleanup(ctx, cmd)
	if err != nil {
		return err
	}
	if err := s.confirmCleanup(cmd, prepared.result); err != nil {
		return err
	}
	return s.applyAndReportCleanup(ctx, cmd, format, prepared)
}

func (s *setupCleanupCommandState) validateInvocation() (string, error) {
	format, err := normalizeOperatorOutputFormat(s.format)
	if err != nil {
		return "", withExitCode(1, err)
	}
	s.format = format
	if err := validateAgentTargetFlags("--keep-agent", s.keepAgentNames, false); err != nil {
		return "", withExitCode(1, err)
	}
	interactive := s.isInteractive != nil && s.isInteractive()
	if len(s.keepAgentNames) == 0 && (!interactive || format == operatorOutputFormatJSON) {
		return "", withExitCode(1, errors.New(
			"setup cleanup requires --keep-agent <name> in non-interactive or JSON mode",
		))
	}
	if format == operatorOutputFormatJSON && !s.dryRun && !s.yes {
		return "", withExitCode(1, errors.New("--format json requires --yes when applying setup cleanup"))
	}
	return format, nil
}

func (s *setupCleanupCommandState) prepareCleanup(
	ctx context.Context,
	cmd *cobra.Command,
) (preparedSetupCleanup, error) {
	resolver := currentResolverOptions()
	supported, err := s.listAgents(resolver)
	if err != nil {
		return preparedSetupCleanup{}, withExitCode(2, err)
	}
	detected, err := s.detectAgents(resolver)
	if err != nil {
		return preparedSetupCleanup{}, withExitCode(2, err)
	}
	keepAgents, err := s.resolveKeepAgents(cmd, supported, detected)
	if err != nil {
		return preparedSetupCleanup{}, withExitCode(1, err)
	}
	catalog, err := s.loadCatalog(ctx, resolver)
	if err != nil {
		return preparedSetupCleanup{}, withExitCode(2, err)
	}
	plan, err := s.planCleanup(setup.CleanupConfig{
		ResolverOptions: resolver,
		Skills:          catalog.Skills,
		KeepAgentNames:  keepAgents,
		Global:          s.global,
		DryRun:          s.dryRun,
	})
	if err != nil {
		return preparedSetupCleanup{}, withExitCode(2, err)
	}
	return preparedSetupCleanup{
		resolver: resolver,
		plan:     plan,
		result:   newSetupCleanupResult(plan, resolver),
	}, nil
}

func (s *setupCleanupCommandState) confirmCleanup(cmd *cobra.Command, result setupCleanupResult) error {
	if s.dryRun || s.yes {
		return nil
	}
	if err := writeSetupCleanupPlan(cmd.OutOrStdout(), result); err != nil {
		return withExitCode(2, err)
	}
	confirmed, err := newPromptSession(cmd).confirm("Apply this setup cleanup plan?", "", false)
	if err != nil {
		return withExitCode(2, fmt.Errorf("confirm setup cleanup: %w", err))
	}
	if !confirmed {
		return withExitCode(1, errors.New("setup cleanup canceled"))
	}
	return nil
}

func (s *setupCleanupCommandState) applyAndReportCleanup(
	ctx context.Context,
	cmd *cobra.Command,
	format string,
	prepared preparedSetupCleanup,
) error {
	applyErr := s.applyPreparedCleanup(ctx, &prepared)
	finalizeSetupCleanupResult(&prepared.result, prepared.plan)
	if err := writeSetupCleanupOutput(cmd.OutOrStdout(), format, prepared.result); err != nil {
		return withExitCode(2, err)
	}
	silenceSetupCleanupJSONError(cmd, format)
	if applyErr != nil {
		return withExitCode(2, applyErr)
	}
	if prepared.result.Status == setupCleanupStatusNeedsReview {
		return withExitCode(1, errors.New("setup cleanup preserved items that require review"))
	}
	return nil
}

func silenceSetupCleanupJSONError(cmd *cobra.Command, format string) {
	if format == operatorOutputFormatJSON {
		cmd.Root().SilenceErrors = true
	}
}

func (s *setupCleanupCommandState) applyPreparedCleanup(
	ctx context.Context,
	prepared *preparedSetupCleanup,
) error {
	if s.dryRun {
		return nil
	}
	applied, err := s.applyCleanup(ctx, prepared.plan)
	prepared.result.Removed = displayCleanupCandidates(applied.Removed, prepared.resolver, s.global)
	if err == nil {
		return nil
	}
	prepared.result.Status = setupCleanupStatusBlocked
	for i := range applied.Failed {
		prepared.result.Diagnostics = append(prepared.result.Diagnostics, setupCleanupDiagnostic{
			Code:        "cleanup_remove_failed",
			Severity:    "error",
			Path:        displayCleanupPath(applied.Failed[i].Path, prepared.resolver, s.global),
			Message:     applied.Failed[i].Message,
			Remediation: "Resolve the filesystem error and rerun setup cleanup",
		})
	}
	return err
}

func (s *setupCleanupCommandState) resolveKeepAgents(
	cmd *cobra.Command,
	supported []setup.Agent,
	detected []setup.Agent,
) ([]string, error) {
	if len(s.keepAgentNames) > 0 {
		selected, err := setup.SelectAgents(supported, s.keepAgentNames)
		if err != nil {
			return nil, err
		}
		return agentNames(selected), nil
	}
	selected, err := selectInteractiveAgent(
		cmd,
		supported,
		detected,
		"Agent to keep",
		"Choose the one agent target to retain; all other managed targets will be inspected",
	)
	if err != nil {
		return nil, fmt.Errorf("select retained agent: %w", err)
	}
	return []string{selected}, nil
}

func newSetupCleanupResult(plan setup.CleanupPlan, resolver setup.ResolverOptions) setupCleanupResult {
	result := setupCleanupResult{
		SchemaVersion: 1,
		Status:        setupCleanupStatusReady,
		DryRun:        plan.DryRun,
		Scope:         string(plan.Scope),
		KeepAgents:    []string{},
		RetainedDirectories: displayCleanupPaths(
			plan.RetainedDirectories,
			resolver,
			plan.Scope == setup.InstallScopeGlobal,
		),
		RemovalCandidates: displayCleanupCandidates(
			plan.RemovalCandidates,
			resolver,
			plan.Scope == setup.InstallScopeGlobal,
		),
		Removed:     []setup.CleanupCandidate{},
		Skipped:     displayCleanupSkipped(plan.Skipped, resolver, plan.Scope == setup.InstallScopeGlobal),
		Diagnostics: []setupCleanupDiagnostic{},
		NextActions: []setupCleanupNextAction{},
	}
	for i := range plan.KeepAgents {
		result.KeepAgents = append(result.KeepAgents, plan.KeepAgents[i].Name)
	}
	return result
}

func finalizeSetupCleanupResult(result *setupCleanupResult, plan setup.CleanupPlan) {
	if result.Status != setupCleanupStatusBlocked && plan.NeedsReview {
		result.Status = setupCleanupStatusNeedsReview
	}
	for i := range result.Skipped {
		result.Diagnostics = append(result.Diagnostics, setupCleanupDiagnostic{
			Code:        result.Skipped[i].Code,
			Severity:    "warning",
			Path:        result.Skipped[i].Path,
			Message:     result.Skipped[i].Message,
			Remediation: result.Skipped[i].Remediation,
		})
		result.NextActions = append(result.NextActions, setupCleanupNextAction{
			Type:        "edit",
			Path:        result.Skipped[i].Path,
			Description: result.Skipped[i].Remediation,
		})
	}
	if result.DryRun && result.Status == setupCleanupStatusReady {
		result.NextActions = append(result.NextActions, setupCleanupNextAction{
			Type:        "command",
			Command:     setupCleanupApplyCommand(result.KeepAgents, result.Scope == string(setup.InstallScopeGlobal)),
			Description: "Apply this cleanup plan",
		})
	}
	slices.Sort(result.KeepAgents)
	slices.SortFunc(result.Diagnostics, func(left, right setupCleanupDiagnostic) int {
		return strings.Compare(left.Code+"\x00"+left.Path, right.Code+"\x00"+right.Path)
	})
	slices.SortFunc(result.NextActions, func(left, right setupCleanupNextAction) int {
		return strings.Compare(
			left.Type+"\x00"+left.Path+"\x00"+left.Command,
			right.Type+"\x00"+right.Path+"\x00"+right.Command,
		)
	})
}

func writeSetupCleanupOutput(out io.Writer, format string, result setupCleanupResult) error {
	if format == operatorOutputFormatJSON {
		if err := writeOperatorJSON(out, result); err != nil {
			return fmt.Errorf("write setup cleanup JSON: %w", err)
		}
		return nil
	}
	if _, err := fmt.Fprintf(
		out,
		"Setup cleanup\nStatus: %s\nDry run: %t\nScope: %s\n",
		result.Status,
		result.DryRun,
		result.Scope,
	); err != nil {
		return fmt.Errorf("write setup cleanup output: %w", err)
	}
	if err := writeSetupCleanupPlan(out, result); err != nil {
		return err
	}
	for _, diagnostic := range result.Diagnostics {
		if _, err := fmt.Fprintf(
			out,
			"- [%s] %s %s: %s\n",
			diagnostic.Severity,
			diagnostic.Code,
			diagnostic.Path,
			diagnostic.Message,
		); err != nil {
			return fmt.Errorf("write setup cleanup diagnostic: %w", err)
		}
	}
	for _, action := range result.NextActions {
		value := action.Command
		if value == "" {
			value = action.Path
		}
		if _, err := fmt.Fprintf(out, "Next action: %s (%s)\n", value, action.Description); err != nil {
			return fmt.Errorf("write setup cleanup next action: %w", err)
		}
	}
	return nil
}

func writeSetupCleanupPlan(out io.Writer, result setupCleanupResult) error {
	if err := writeSetupCleanupStringSection(out, "Keep agents", result.KeepAgents, false); err != nil {
		return err
	}
	if err := writeSetupCleanupStringSection(
		out,
		"Retained directories",
		result.RetainedDirectories,
		false,
	); err != nil {
		return err
	}
	if err := writeSetupCleanupCandidates(out, result.RemovalCandidates); err != nil {
		return err
	}
	return writeSetupCleanupSkipped(out, result.Skipped)
}

func writeSetupCleanupStringSection(out io.Writer, title string, values []string, emptyNone bool) error {
	if _, err := fmt.Fprintln(out, title+":"); err != nil {
		return err
	}
	if len(values) == 0 && emptyNone {
		_, err := fmt.Fprintln(out, "  none")
		return err
	}
	for _, value := range values {
		if _, err := fmt.Fprintln(out, "  "+value); err != nil {
			return err
		}
	}
	return nil
}

func writeSetupCleanupCandidates(out io.Writer, candidates []setup.CleanupCandidate) error {
	if _, err := fmt.Fprintln(out, "Safe removal candidates:"); err != nil {
		return err
	}
	if len(candidates) == 0 {
		if _, err := fmt.Fprintln(out, "  none"); err != nil {
			return err
		}
	}
	for _, candidate := range candidates {
		if _, err := fmt.Fprintf(
			out,
			"  %s  %s  %s\n",
			candidate.Path,
			candidate.Mode,
			candidate.Ownership,
		); err != nil {
			return err
		}
	}
	return nil
}

func writeSetupCleanupSkipped(out io.Writer, skippedItems []setup.CleanupSkipped) error {
	if len(skippedItems) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(out, "Preserved for review:"); err != nil {
		return err
	}
	for _, skipped := range skippedItems {
		if _, err := fmt.Fprintf(out, "  %s  %s\n", skipped.Path, skipped.Code); err != nil {
			return err
		}
	}
	return nil
}

func displayCleanupCandidates(
	items []setup.CleanupCandidate,
	resolver setup.ResolverOptions,
	global bool,
) []setup.CleanupCandidate {
	result := make([]setup.CleanupCandidate, len(items))
	copy(result, items)
	for i := range result {
		result[i].Path = displayCleanupPath(result[i].Path, resolver, global)
	}
	return result
}

func displayCleanupSkipped(
	items []setup.CleanupSkipped,
	resolver setup.ResolverOptions,
	global bool,
) []setup.CleanupSkipped {
	result := make([]setup.CleanupSkipped, len(items))
	copy(result, items)
	for i := range result {
		result[i].Path = displayCleanupPath(result[i].Path, resolver, global)
	}
	return result
}

func displayCleanupPaths(paths []string, resolver setup.ResolverOptions, global bool) []string {
	result := make([]string, 0, len(paths))
	for _, path := range paths {
		result = append(result, displayCleanupPath(path, resolver, global))
	}
	return result
}

func displayCleanupPath(path string, resolver setup.ResolverOptions, global bool) string {
	if global {
		return filepath.Clean(path)
	}
	workspaceRoot, _, err := resolveSetupAssetRoots(resolver)
	if err != nil {
		return filepath.Clean(path)
	}
	relative, err := filepath.Rel(workspaceRoot, path)
	if err != nil {
		return filepath.Clean(path)
	}
	return filepath.ToSlash(relative)
}

func setupCleanupApplyCommand(keepAgents []string, global bool) string {
	agents := append([]string(nil), keepAgents...)
	slices.Sort(agents)
	args := []string{"productize", "setup", "cleanup"}
	for _, agent := range agents {
		args = append(args, "--keep-agent", agent)
	}
	if global {
		args = append(args, "--global")
	}
	args = append(args, "--yes")
	return strings.Join(args, " ")
}
