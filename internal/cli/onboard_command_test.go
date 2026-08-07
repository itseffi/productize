package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	apicore "github.com/itseffi/productize/internal/api/core"
	"github.com/itseffi/productize/internal/core/model"
	"github.com/spf13/cobra"
)

func TestOnboardExistingHelpShowsUnifiedFlags(t *testing.T) {
	t.Parallel()

	output, err := executeRootCommand("onboard", "existing", "--help")
	if err != nil {
		t.Fatalf("execute onboard existing help: %v", err)
	}
	for _, snippet := range []string{
		"productize onboard existing [path]",
		"--agent",
		"--all-agents",
		"--skip-setup",
		"--no-tactical",
		"--skip-register",
		"--exclude",
		"--dry-run",
		"--format",
	} {
		if !strings.Contains(output, snippet) {
			t.Fatalf("expected help to include %q\noutput:\n%s", snippet, output)
		}
	}
}

func TestOnboardExistingDryRunNextActionPreservesEffectiveFlags(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "repo with space")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("create repository root: %v", err)
	}
	writeCLITestFile(t, root, "go.mod", "module example.com/onboard\n")

	output, err := executeRootCommand(
		"onboard",
		"existing",
		root,
		"--skip-setup",
		"--name",
		"Demo Workspace",
		"--exclude",
		"vendor files",
		"--exclude",
		"it's-generated",
		"--force",
		"--format",
		"json",
		"--dry-run",
	)
	if err != nil {
		t.Fatalf("execute onboarding dry-run: %v\noutput:\n%s", err, output)
	}
	var result onboardResult
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		t.Fatalf("decode onboarding result: %v\noutput:\n%s", err, output)
	}
	if len(result.NextActions) != 1 {
		t.Fatalf("next actions = %#v, want one apply command", result.NextActions)
	}
	wantRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve repository root: %v", err)
	}
	want := "productize onboard existing '" + wantRoot + "'" +
		" --skip-setup --name 'Demo Workspace'" +
		" --exclude 'it'\"'\"'s-generated' --exclude 'vendor files'" +
		" --force --format json --yes"
	if result.NextActions[0].Command != want {
		t.Fatalf("apply command\nwant: %s\n got: %s", want, result.NextActions[0].Command)
	}
}

func TestOnboardExistingDryRunEmitsStableJSONWithoutMutations(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeCLITestFile(t, root, "go.mod", "module example.com/onboard\n")

	output, err := executeRootCommand(
		"onboard",
		"existing",
		root,
		"--skip-setup",
		"--format",
		"json",
		"--dry-run",
	)
	if err != nil {
		t.Fatalf("execute onboarding dry-run: %v\noutput:\n%s", err, output)
	}
	var result onboardResult
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		t.Fatalf("decode onboarding result: %v\noutput:\n%s", err, output)
	}
	wantRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve temporary root: %v", err)
	}
	if result.SchemaVersion != 1 || !result.DryRun || result.WorkspaceRoot != wantRoot {
		t.Fatalf("unexpected onboarding envelope: %#v", result)
	}
	if result.Knowledge.Status != onboardStepPlanned {
		t.Fatalf("knowledge status = %q, want planned", result.Knowledge.Status)
	}
	if result.Setup.Status != onboardStepSkipped {
		t.Fatalf("setup status = %q, want skipped", result.Setup.Status)
	}
	if result.WorkspaceRegistration.Status != onboardStepPlanned {
		t.Fatalf("registration status = %q, want planned", result.WorkspaceRegistration.Status)
	}
	if result.WorkspaceRegistration.Action != "ensure_registered" {
		t.Fatalf("registration action = %q, want ensure_registered", result.WorkspaceRegistration.Action)
	}
	if _, err := os.Stat(filepath.Join(root, model.WorkflowRootDirName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run created Productize files: %v", err)
	}
}

func TestApplyAdoptionResultPreservesAutomationSummary(t *testing.T) {
	t.Parallel()

	result := &onboardResult{}
	applyAdoptionResult(result, &model.ProjectAdoptionResult{
		Inventory: model.ProjectInventorySummary{AutomationDetected: 4},
	}, true)

	if result.Inventory.AutomationDetected != 4 {
		t.Fatalf("AutomationDetected = %d, want 4", result.Inventory.AutomationDetected)
	}
}

func TestOnboardNeedsReviewStillReportsOptionalSetupCleanup(t *testing.T) {
	t.Parallel()

	cleanupCommand := "productize setup cleanup --keep-agent codex --yes"
	result := &onboardResult{
		Status: onboardStatusNeedsReview,
		Setup: onboardSetupStep{
			Status:         onboardStepChanged,
			CleanupCommand: cleanupCommand,
		},
		Diagnostics: []onboardDiagnostic{{
			Code:        "knowledge_review",
			Severity:    "warning",
			Message:     "Review imported knowledge",
			Remediation: "Review generated project knowledge",
		}},
	}
	actions := nextOnboardActions(result)
	if !slices.ContainsFunc(actions, func(action onboardNextAction) bool {
		return action.Command == cleanupCommand && action.Description ==
			"Optionally remove old Productize-managed agent targets"
	}) {
		t.Fatalf("optional cleanup action missing from needs-review result: %#v", actions)
	}
}

func TestOnboardExistingAppliesKnowledgeAndEndsWithCreatePRD(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeCLITestFile(t, root, "go.mod", "module example.com/onboard\n")

	output, err := executeRootCommand(
		"onboard",
		"existing",
		root,
		"--skip-setup",
		"--skip-register",
		"--yes",
		"--format",
		"json",
	)
	if err != nil {
		t.Fatalf("execute onboarding: %v\noutput:\n%s", err, output)
	}
	var result onboardResult
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		t.Fatalf("decode onboarding result: %v\noutput:\n%s", err, output)
	}
	if result.Status != onboardStatusReady || result.Knowledge.Status != onboardStepChanged {
		t.Fatalf("unexpected onboarding statuses: overall=%q knowledge=%q", result.Status, result.Knowledge.Status)
	}
	if len(result.NextActions) != 1 || result.NextActions[0].Command != "/create-prd <feature>" {
		t.Fatalf("unexpected next actions: %#v", result.NextActions)
	}
	for _, name := range []string{
		model.ProjectContextFileName,
		model.ProjectConventionsName,
		model.ProjectArchitectureName,
		model.ProjectDecisionsFileName,
		model.ProjectConstraintsName,
	} {
		if _, err := os.Stat(filepath.Join(model.ProjectBaseDirForWorkspace(root), name)); err != nil {
			t.Fatalf("stat generated knowledge %s: %v", name, err)
		}
	}
}

func TestOnboardExistingNeedsReviewWritesUsableKnowledgeAndReturnsExitOne(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeCLITestFile(t, root, "go.mod", "module example.com/onboard\n")
	writeCLITestFile(t, root, "apps/broken/package.json", "{")

	output, err := executeRootCommand(
		"onboard",
		"existing",
		root,
		"--skip-setup",
		"--skip-register",
		"--yes",
		"--format",
		"json",
	)
	if err == nil {
		t.Fatalf("needs-review onboarding error = nil\noutput:\n%s", output)
	}
	assertCommandExitCode(t, err, 1)
	var result onboardResult
	if decodeErr := json.Unmarshal([]byte(output), &result); decodeErr != nil {
		t.Fatalf("decode needs-review result: %v\noutput:\n%s", decodeErr, output)
	}
	if result.Status != onboardStatusNeedsReview || result.Knowledge.Status != onboardStepNeedsReview {
		t.Fatalf("unexpected needs-review statuses: %#v", result)
	}
	if _, statErr := os.Stat(filepath.Join(
		model.ProjectBaseDirForWorkspace(root),
		model.ProjectContextFileName,
	)); statErr != nil {
		t.Fatalf("usable knowledge was not written: %v", statErr)
	}
}

func TestOnboardExistingProtectedKnowledgeBlocksAllApplySteps(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeCLITestFile(t, root, "go.mod", "module example.com/onboard\n")
	protectedPath := filepath.Join(model.ProjectBaseDirForWorkspace(root), model.ProjectContextFileName)
	writeCLITestFile(t, root, filepath.ToSlash(filepath.Join(
		model.WorkflowRootDirName,
		model.WorkflowProjectDirName,
		model.ProjectContextFileName,
	)), "human-owned\n")

	output, err := executeRootCommand(
		"onboard",
		"existing",
		root,
		"--skip-setup",
		"--skip-register",
		"--yes",
		"--format",
		"json",
	)
	if err == nil {
		t.Fatalf("protected onboarding error = nil\noutput:\n%s", output)
	}
	assertCommandExitCode(t, err, 1)
	var result onboardResult
	if decodeErr := json.Unmarshal([]byte(output), &result); decodeErr != nil {
		t.Fatalf("decode blocked onboarding result: %v\noutput:\n%s", decodeErr, output)
	}
	if result.Status != onboardStatusBlocked || result.Knowledge.Status != onboardStepFailed {
		t.Fatalf("unexpected blocked result: %#v", result)
	}
	content, readErr := os.ReadFile(protectedPath)
	if readErr != nil {
		t.Fatalf("read protected knowledge: %v", readErr)
	}
	if string(content) != "human-owned\n" {
		t.Fatalf("protected knowledge changed: %q", content)
	}
	conventionsPath := filepath.Join(model.ProjectBaseDirForWorkspace(root), model.ProjectConventionsName)
	if _, statErr := os.Stat(conventionsPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("preflight blocker allowed partial knowledge writes: %v", statErr)
	}
}

func TestOnboardExistingRegistersWorkspaceAfterLocalApply(t *testing.T) {
	root := t.TempDir()
	writeCLITestFile(t, root, "go.mod", "module example.com/onboard\n")
	stub := &stubDaemonCommandClient{register: apicore.WorkspaceRegisterResult{
		Created: true,
		Workspace: apicore.Workspace{
			ID:      "workspace-1",
			RootDir: root,
			Name:    "Onboarded",
		},
	}}
	client := &recordingOnboardDaemonClient{daemonCommandClient: stub}
	state := newOnboardCommandState()
	ensureCalls := 0
	state.ensureDaemon = func(context.Context) (daemonCommandClient, error) {
		ensureCalls++
		return client, nil
	}
	state.isInteractive = func() bool { return false }
	cmd := newOnboardExistingCommandWithState(state)

	output, err := executeCommandCombinedOutput(
		cmd,
		nil,
		root,
		"--skip-setup",
		"--yes",
		"--name",
		"Onboarded",
		"--format",
		"json",
	)
	if err != nil {
		t.Fatalf("execute onboarding with registration: %v\noutput:\n%s", err, output)
	}
	var result onboardResult
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		t.Fatalf("decode onboarding result: %v\noutput:\n%s", err, output)
	}
	if ensureCalls != 1 {
		t.Fatalf("daemon ensure calls = %d, want 1", ensureCalls)
	}
	if client.root != result.WorkspaceRoot || client.name != "Onboarded" {
		t.Fatalf("registration request = root %q name %q", client.root, client.name)
	}
	if result.WorkspaceRegistration.Status != onboardStepChanged ||
		result.WorkspaceRegistration.Workspace == nil ||
		result.WorkspaceRegistration.Workspace.ID != "workspace-1" {
		t.Fatalf("unexpected registration result: %#v", result.WorkspaceRegistration)
	}
}

func TestOnboardExistingDryRunNeverStartsDaemon(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeCLITestFile(t, root, "go.mod", "module example.com/onboard\n")
	state := newOnboardCommandState()
	state.isInteractive = func() bool { return false }
	ensureCalls := 0
	state.ensureDaemon = func(context.Context) (daemonCommandClient, error) {
		ensureCalls++
		return nil, errors.New("daemon must not start during dry-run")
	}
	cmd := newOnboardExistingCommandWithState(state)

	output, err := executeCommandCombinedOutput(
		cmd,
		nil,
		root,
		"--skip-setup",
		"--dry-run",
		"--format",
		"json",
	)
	if err != nil {
		t.Fatalf("execute onboarding dry-run: %v\noutput:\n%s", err, output)
	}
	if ensureCalls != 0 {
		t.Fatalf("daemon ensure calls = %d, want zero", ensureCalls)
	}
}

func TestOnboardExistingSetupFailurePreservesKnowledgeAndStopsRegistration(t *testing.T) {
	root := t.TempDir()
	writeCLITestFile(t, root, "go.mod", "module example.com/onboard\n")
	state := newOnboardCommandState()
	state.isInteractive = func() bool { return false }
	state.buildSetupPlan = func(
		context.Context,
		*cobra.Command,
		string,
		onboardCommandOptions,
	) (onboardSetupPlan, error) {
		return onboardSetupPlan{
			Step: onboardSetupStep{
				Status:         onboardStepPlanned,
				SelectedAgents: []string{"codex"},
				Changes:        1,
			},
			apply: func(context.Context) (onboardSetupStep, error) {
				return onboardSetupStep{
					Status:         onboardStepFailed,
					SelectedAgents: []string{"codex"},
					Changes:        1,
				}, errors.New("synthetic setup failure")
			},
		}, nil
	}
	ensureCalls := 0
	state.ensureDaemon = func(context.Context) (daemonCommandClient, error) {
		ensureCalls++
		return nil, errors.New("registration must not run after setup failure")
	}
	cmd := newOnboardExistingCommandWithState(state)

	output, err := executeCommandCombinedOutput(
		cmd,
		nil,
		root,
		"--agent",
		"codex",
		"--yes",
		"--format",
		"json",
	)
	if err == nil {
		t.Fatalf("setup failure error = nil\noutput:\n%s", output)
	}
	assertCommandExitCode(t, err, 2)
	var result onboardResult
	if decodeErr := json.Unmarshal([]byte(output), &result); decodeErr != nil {
		t.Fatalf("decode setup failure result: %v\noutput:\n%s", decodeErr, output)
	}
	if result.Knowledge.Status != onboardStepChanged || result.Setup.Status != onboardStepFailed ||
		result.WorkspaceRegistration.Status != onboardStepPlanned {
		t.Fatalf("unexpected partial setup failure result: %#v", result)
	}
	if ensureCalls != 0 {
		t.Fatalf("daemon ensure calls = %d, want zero", ensureCalls)
	}
	if _, statErr := os.Stat(filepath.Join(
		model.ProjectBaseDirForWorkspace(root),
		model.ProjectContextFileName,
	)); statErr != nil {
		t.Fatalf("knowledge was not retained after setup failure: %v", statErr)
	}

	rerunOutput, rerunErr := executeRootCommand(
		"onboard",
		"existing",
		root,
		"--skip-setup",
		"--skip-register",
		"--yes",
		"--format",
		"json",
	)
	if rerunErr != nil {
		t.Fatalf("rerun after setup failure: %v\noutput:\n%s", rerunErr, rerunOutput)
	}
	var rerun onboardResult
	if decodeErr := json.Unmarshal([]byte(rerunOutput), &rerun); decodeErr != nil {
		t.Fatalf("decode rerun result: %v", decodeErr)
	}
	if rerun.Knowledge.Status != onboardStepCurrent {
		t.Fatalf("rerun knowledge status = %q, want current", rerun.Knowledge.Status)
	}
}

func TestOnboardExistingRegistrationFailureRetainsLocalApplyAndRerunsSafely(t *testing.T) {
	root := t.TempDir()
	writeCLITestFile(t, root, "go.mod", "module example.com/onboard\n")
	state := newOnboardCommandState()
	state.isInteractive = func() bool { return false }
	state.ensureDaemon = func(context.Context) (daemonCommandClient, error) {
		return &stubDaemonCommandClient{registerErr: errors.New("synthetic registration failure")}, nil
	}
	cmd := newOnboardExistingCommandWithState(state)

	output, err := executeCommandCombinedOutput(
		cmd,
		nil,
		root,
		"--skip-setup",
		"--yes",
		"--format",
		"json",
	)
	if err == nil {
		t.Fatalf("registration failure error = nil\noutput:\n%s", output)
	}
	assertCommandExitCode(t, err, 2)
	var result onboardResult
	if decodeErr := json.Unmarshal([]byte(output), &result); decodeErr != nil {
		t.Fatalf("decode registration failure result: %v\noutput:\n%s", decodeErr, output)
	}
	if result.Knowledge.Status != onboardStepChanged ||
		result.WorkspaceRegistration.Status != onboardStepFailed {
		t.Fatalf("unexpected registration failure result: %#v", result)
	}

	runAgain := newOnboardCommandState()
	runAgain.isInteractive = func() bool { return false }
	runAgain.ensureDaemon = func(context.Context) (daemonCommandClient, error) {
		return &stubDaemonCommandClient{register: apicore.WorkspaceRegisterResult{
			Created: true,
			Workspace: apicore.Workspace{
				ID:      "workspace-rerun",
				RootDir: root,
			},
		}}, nil
	}
	rerunCommand := newOnboardExistingCommandWithState(runAgain)
	rerunOutput, rerunErr := executeCommandCombinedOutput(
		rerunCommand,
		nil,
		root,
		"--skip-setup",
		"--yes",
		"--format",
		"json",
	)
	if rerunErr != nil {
		t.Fatalf("rerun after registration failure: %v\noutput:\n%s", rerunErr, rerunOutput)
	}
	var rerun onboardResult
	if decodeErr := json.Unmarshal([]byte(rerunOutput), &rerun); decodeErr != nil {
		t.Fatalf("decode registration rerun: %v", decodeErr)
	}
	if rerun.Knowledge.Status != onboardStepCurrent ||
		rerun.WorkspaceRegistration.Status != onboardStepChanged {
		t.Fatalf("unexpected registration rerun result: %#v", rerun)
	}
}

func TestOnboardExistingInteractiveApplyUsesOneCombinedConfirmation(t *testing.T) {
	root := t.TempDir()
	writeCLITestFile(t, root, "go.mod", "module example.com/onboard\n")
	state := newOnboardCommandState()
	state.isInteractive = func() bool { return true }
	state.buildSetupPlan = func(
		context.Context,
		*cobra.Command,
		string,
		onboardCommandOptions,
	) (onboardSetupPlan, error) {
		return onboardSetupPlan{
			Step: onboardSetupStep{Status: onboardStepCurrent, SelectedAgents: []string{"codex"}},
			apply: func(context.Context) (onboardSetupStep, error) {
				return onboardSetupStep{Status: onboardStepCurrent, SelectedAgents: []string{"codex"}}, nil
			},
		}, nil
	}
	confirmCalls := 0
	state.confirm = func(*cobra.Command) (bool, error) {
		confirmCalls++
		return true, nil
	}
	cmd := newOnboardExistingCommandWithState(state)

	output, err := executeCommandCombinedOutput(
		cmd,
		nil,
		root,
		"--agent",
		"codex",
		"--skip-register",
	)
	if err != nil {
		t.Fatalf("execute interactive onboarding: %v\noutput:\n%s", err, output)
	}
	if confirmCalls != 1 {
		t.Fatalf("combined confirmation calls = %d, want one", confirmCalls)
	}
}

type recordingOnboardDaemonClient struct {
	daemonCommandClient
	root string
	name string
}

func (c *recordingOnboardDaemonClient) RegisterWorkspace(
	ctx context.Context,
	root string,
	name string,
) (apicore.WorkspaceRegisterResult, error) {
	c.root = root
	c.name = name
	return c.daemonCommandClient.RegisterWorkspace(ctx, root, name)
}

func TestOnboardExistingSetupDryRunApplyAndIdempotentRerun(t *testing.T) {
	root := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	writeCLITestFile(t, root, "go.mod", "module example.com/onboard\n")

	baseArgs := []string{
		"onboard",
		"existing",
		root,
		"--agent",
		"codex",
		"--core-only",
		"--copy",
		"--skip-register",
		"--format",
		"json",
	}
	dryRunArgs := append(cloneStrings(baseArgs), "--dry-run")
	dryRunOutput, err := executeRootCommand(dryRunArgs...)
	if err != nil {
		t.Fatalf("execute setup onboarding dry-run: %v\noutput:\n%s", err, dryRunOutput)
	}
	var dryRunResult onboardResult
	if err := json.Unmarshal([]byte(dryRunOutput), &dryRunResult); err != nil {
		t.Fatalf("decode setup dry-run result: %v\noutput:\n%s", err, dryRunOutput)
	}
	if dryRunResult.Setup.Status != onboardStepPlanned || dryRunResult.Setup.Changes == 0 {
		t.Fatalf("unexpected setup dry-run result: %#v", dryRunResult.Setup)
	}
	summary := dryRunResult.Setup.DirectorySummary
	if !reflect.DeepEqual(summary.SelectedAgents, []string{"Codex"}) ||
		!reflect.DeepEqual(
			summary.AgentSkillDirectories,
			[]setupDirectoryEntry{{Path: ".agents/skills", Mode: "copy"}},
		) ||
		!slices.Contains(summary.SharedProductizeMetadata, ".productize/catalog") ||
		len(summary.OtherAgentDirectories) != 0 || summary.SkillCount == 0 {
		t.Fatalf("unexpected onboarding directory summary: %#v", summary)
	}
	wantFlags := " --agent 'codex' --copy --core-only --skip-register --format json --yes"
	if len(dryRunResult.NextActions) != 1 ||
		!strings.HasSuffix(dryRunResult.NextActions[0].Command, wantFlags) {
		t.Fatalf("setup apply action did not preserve selection: %#v", dryRunResult.NextActions)
	}
	if _, err := os.Stat(filepath.Join(root, ".agents")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("setup dry-run created agent assets: %v", err)
	}

	applyArgs := append(cloneStrings(baseArgs), "--yes")
	applyOutput, err := executeRootCommand(applyArgs...)
	if err != nil {
		t.Fatalf("execute setup onboarding: %v\noutput:\n%s", err, applyOutput)
	}
	var applyResult onboardResult
	if err := json.Unmarshal([]byte(applyOutput), &applyResult); err != nil {
		t.Fatalf("decode setup apply result: %v\noutput:\n%s", err, applyOutput)
	}
	if applyResult.Setup.Status != onboardStepChanged {
		t.Fatalf("setup apply status = %q, want changed", applyResult.Setup.Status)
	}
	productizeSkill := filepath.Join(root, ".agents", "skills", "productize", "SKILL.md")
	if _, err := os.Stat(productizeSkill); err != nil {
		t.Fatalf("stat installed Productize skill: %v", err)
	}

	rerunOutput, err := executeRootCommand(applyArgs...)
	if err != nil {
		t.Fatalf("rerun setup onboarding: %v\noutput:\n%s", err, rerunOutput)
	}
	var rerunResult onboardResult
	if err := json.Unmarshal([]byte(rerunOutput), &rerunResult); err != nil {
		t.Fatalf("decode setup rerun result: %v\noutput:\n%s", err, rerunOutput)
	}
	if rerunResult.Setup.Status != onboardStepCurrent || rerunResult.Setup.Changes != 0 {
		t.Fatalf("setup rerun was not current: %#v", rerunResult.Setup)
	}
	if err := os.WriteFile(productizeSkill, []byte("drifted user content\n"), 0o644); err != nil {
		t.Fatalf("create setup drift: %v", err)
	}
	driftOutput, err := executeRootCommand(dryRunArgs...)
	if err != nil {
		t.Fatalf("preview drifted setup: %v\noutput:\n%s", err, driftOutput)
	}
	var driftResult onboardResult
	if err := json.Unmarshal([]byte(driftOutput), &driftResult); err != nil {
		t.Fatalf("decode drift preview: %v", err)
	}
	if driftResult.Status != onboardStatusNeedsReview ||
		driftResult.Setup.Status != onboardStepNeedsReview ||
		len(driftResult.Setup.OverwriteTargets) == 0 {
		t.Fatalf("drift overwrite was not exposed for review: %#v", driftResult.Setup)
	}
}

func TestOnboardExistingNonInteractiveSetupRequiresExplicitTarget(t *testing.T) {
	t.Parallel()

	state := newOnboardCommandState()
	state.isInteractive = func() bool { return false }
	cmd := newOnboardExistingCommandWithState(state)
	root := t.TempDir()

	_, err := executeCommandCombinedOutput(cmd, nil, root, "--dry-run", "--skip-register")
	if err == nil {
		t.Fatal("non-interactive onboarding error = nil")
	}
	assertCommandExitCode(t, err, 1)
}

func TestOnboardExistingRejectsSetupOnlyFlagsWhenSetupIsSkipped(t *testing.T) {
	t.Parallel()

	state := newOnboardCommandState()
	state.isInteractive = func() bool { return false }
	cmd := newOnboardExistingCommandWithState(state)

	_, err := executeCommandCombinedOutput(cmd, nil, "--skip-setup", "--global", "--dry-run")
	if err == nil {
		t.Fatal("setup-only flag validation error = nil")
	}
	assertCommandExitCode(t, err, 1)
}

func TestOnboardExistingMissingExplicitPathReturnsSelectionExitCode(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "missing")
	output, err := executeRootCommand(
		"onboard",
		"existing",
		missing,
		"--skip-setup",
		"--skip-register",
		"--yes",
		"--format",
		"json",
	)
	if err == nil {
		t.Fatalf("missing path error = nil\noutput:\n%s", output)
	}
	assertCommandExitCode(t, err, 1)
	var result onboardResult
	if decodeErr := json.Unmarshal([]byte(output), &result); decodeErr != nil {
		t.Fatalf("decode missing-path result: %v\noutput:\n%s", decodeErr, output)
	}
	if result.Status != onboardStatusBlocked {
		t.Fatalf("missing-path status = %q, want blocked", result.Status)
	}
}

func assertCommandExitCode(t *testing.T, err error, want int) {
	t.Helper()
	var exitErr interface{ ExitCode() int }
	if !errors.As(err, &exitErr) {
		t.Fatalf("error %T does not expose an exit code: %v", err, err)
	}
	if exitErr.ExitCode() != want {
		t.Fatalf("exit code = %d, want %d", exitErr.ExitCode(), want)
	}
}
