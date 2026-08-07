package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itseffi/productize/internal/setup"
	"github.com/spf13/cobra"
)

func TestInteractiveAgentSelectionUsesExactlyOneDefault(t *testing.T) {
	t.Parallel()

	supported := []setup.Agent{
		{Name: "codex", DisplayName: "Codex", ProjectRootDir: ".agents/skills", Universal: true},
		{Name: "claude-code", DisplayName: "Claude Code", ProjectRootDir: ".claude/skills"},
	}
	tests := []struct {
		name     string
		detected []setup.Agent
		input    string
		want     string
		wantErr  string
	}{
		{
			name:     "one detected agent is the only default",
			detected: []setup.Agent{supported[0]},
			input:    "\n",
			want:     "codex",
		},
		{
			name:     "several detected agents require a choice",
			detected: supported,
			input:    "\n",
			wantErr:  "selection is required",
		},
		{
			name:  "no detected agents require a choice",
			input: "2\n",
			want:  "claude-code",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cmd := &cobra.Command{Use: "setup"}
			cmd.SetIn(strings.NewReader(tt.input))
			cmd.SetOut(&bytes.Buffer{})
			selected, err := selectInteractiveAgent(cmd, supported, tt.detected, "Target Agent", "Choose one")
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("selection error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("select interactive agent: %v", err)
			}
			if selected != tt.want {
				t.Fatalf("selected agent = %q, want %q", selected, tt.want)
			}
		})
	}
}

func TestSetupDirectorySummaryShowsOnlyUniqueSelectedDirectories(t *testing.T) {
	t.Parallel()

	workspaceRoot := t.TempDir()
	homeDir := t.TempDir()
	resolver := setup.ResolverOptions{CWD: workspaceRoot, HomeDir: homeDir}
	supported, err := setup.SupportedAgents(resolver)
	if err != nil {
		t.Fatalf("list supported agents: %v", err)
	}
	previews, err := setup.PreviewSelectedSkills(
		resolver,
		[]setup.Skill{{Name: "productize", Directory: "productize", Origin: setup.AssetOriginBundled}},
		[]string{"codex", "opencode"},
		false,
		setup.InstallModeCopy,
	)
	if err != nil {
		t.Fatalf("preview shared setup targets: %v", err)
	}
	summary, err := buildSetupDirectorySummary(
		resolver,
		setup.InstallConfig{
			ResolverOptions: resolver,
			AgentNames:      []string{"codex", "opencode"},
			Mode:            setup.InstallModeCopy,
		},
		supported,
		previews,
		[]setup.ReusableAgentPreviewItem{{
			ReusableAgent: setup.ReusableAgent{Name: "architect-advisor"},
			TargetPath:    filepath.Join(workspaceRoot, ".productize", "agents", "architect-advisor"),
		}},
	)
	if err != nil {
		t.Fatalf("build setup directory summary: %v", err)
	}
	var output bytes.Buffer
	if err := printSetupDirectorySummary(&output, summary, ""); err != nil {
		t.Fatalf("print setup directory summary: %v", err)
	}
	content := output.String()
	for _, snippet := range []string{
		"Selected agents:\n  Codex\n  OpenCode",
		"Agent skill directories:\n  .agents/skills  copy",
		"Shared Productize metadata:\n  .productize/agents\n  .productize/catalog",
		"Other agent directories modified:\n  none",
		"Skills: 1  Overwrites: 0  Method: copy  Reusable agents: 1",
	} {
		if !strings.Contains(content, snippet) {
			t.Fatalf("summary missing %q\noutput:\n%s", snippet, content)
		}
	}
	if strings.Contains(content, ".claude") || strings.Count(content, ".agents/skills") != 1 {
		t.Fatalf("summary contains unselected or duplicate directories:\n%s", content)
	}
}

func TestSetupHelpShowsSetupFlagsOnly(t *testing.T) {
	t.Parallel()

	output, err := executeRootCommand("setup", "--help")
	if err != nil {
		t.Fatalf("execute setup help: %v", err)
	}

	required := []string{
		"--agent",
		"--skill",
		"--global",
		"--copy",
		"--list",
		"--doctor",
		"--format",
		"--yes",
		"--all",
		"--all-agents",
		"--core-only",
		"--no-tactical",
	}
	for _, snippet := range required {
		if !strings.Contains(output, snippet) {
			t.Fatalf("expected setup help to include %q\noutput:\n%s", snippet, output)
		}
	}

	forbidden := []string{"--provider", "--pr", "--tasks-dir", "--batch-size", "--concurrent"}
	for _, snippet := range forbidden {
		if strings.Contains(output, snippet) {
			t.Fatalf("expected setup help to omit %q\noutput:\n%s", snippet, output)
		}
	}
}

func TestSetupSkillSelectionDefaultsToFullCatalogAndSupportsCoreOnly(t *testing.T) {
	t.Parallel()

	skills := []setup.Skill{
		{Name: "productize", Description: "Core workflow"},
		{Name: "create-prd", Description: "Create PRD"},
		{Name: "productize-pricing-strategy", Description: "Pricing"},
	}

	state := newSetupCommandState()
	selected := state.resolveSkillSelection(skills)
	if got := strings.Join(selected, ","); got != "productize,create-prd,productize-pricing-strategy" {
		t.Fatalf("default skill selection = %q, want full catalog", got)
	}

	state = newSetupCommandState()
	state.coreOnly = true
	selected = state.resolveSkillSelection(skills)
	if got := strings.Join(selected, ","); got != "productize,create-prd" {
		t.Fatalf("core-only skill selection = %q, want core skills only", got)
	}

	state = newSetupCommandState()
	state.noTactical = true
	selected = state.resolveSkillSelection(skills)
	if got := strings.Join(selected, ","); got != "productize,create-prd" {
		t.Fatalf("no-tactical skill selection = %q, want core skills only", got)
	}

	state = newSetupCommandState()
	state.coreOnly = true
	state.skillNames = []string{"productize-pricing-strategy"}
	selected = state.resolveSkillSelection(skills)
	if got := strings.Join(selected, ","); got != "productize-pricing-strategy" {
		t.Fatalf("explicit skill selection = %q, want explicit override", got)
	}
}

func TestSetupRunYesRequiresExplicitTarget(t *testing.T) {
	t.Parallel()

	state := newSetupCommandState()
	state.loadCatalog = func(_ context.Context, _ setup.ResolverOptions) (setup.EffectiveCatalog, error) {
		return setup.EffectiveCatalog{
			Skills: []setup.Skill{{Name: "create-prd", Description: "Create a PRD"}},
		}, nil
	}
	state.listAgents = func(setup.ResolverOptions) ([]setup.Agent, error) {
		return []setup.Agent{
			{
				Name:           "codex",
				DisplayName:    "Codex",
				ProjectRootDir: ".agents/skills",
				GlobalRootDir:  ".codex/skills",
				Universal:      true,
			},
		}, nil
	}
	state.detectAgents = func(setup.ResolverOptions) ([]setup.Agent, error) {
		return nil, nil
	}
	state.yes = true

	cmd := &cobra.Command{Use: "setup"}
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.Flags().Bool("global", false, "global")
	cmd.Flags().Bool("copy", false, "copy")

	err := state.run(cmd, nil)
	if err == nil {
		t.Fatal("expected setup run to fail without an explicit target")
	}
	if !strings.Contains(err.Error(), "requires an explicit target") {
		t.Fatalf("expected explicit target error, got %v", err)
	}
}

func TestSetupRunAllAgentsRequiresExplicitOptIn(t *testing.T) {
	t.Parallel()

	state := newSetupCommandState()
	state.all = true
	state.loadCatalog = func(_ context.Context, _ setup.ResolverOptions) (setup.EffectiveCatalog, error) {
		return setup.EffectiveCatalog{
			Skills: []setup.Skill{{Name: "create-prd", Description: "Create a PRD"}},
		}, nil
	}

	cmd := &cobra.Command{Use: "setup"}
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})

	err := state.run(cmd, nil)
	if err == nil {
		t.Fatal("expected deprecated --all to fail without explicit agent scope")
	}
	if !strings.Contains(err.Error(), "--all no longer selects every agent") {
		t.Fatalf("unexpected --all error: %v", err)
	}
}

func TestSetupListIncludesExtensionSourcesAndConflictWarnings(t *testing.T) {
	t.Parallel()

	state := newSetupCommandState()
	state.loadCatalog = func(_ context.Context, _ setup.ResolverOptions) (setup.EffectiveCatalog, error) {
		return setup.EffectiveCatalog{
			Skills: []setup.Skill{
				{Name: "productize", Description: "Core workflow", Origin: setup.AssetOriginBundled},
				{
					Name:            "idea-pack",
					Description:     "Extension workflow",
					Origin:          setup.AssetOriginExtension,
					ExtensionName:   "idea-ext",
					ExtensionSource: "workspace",
				},
			},
			ReusableAgents: []setup.ReusableAgent{
				{
					Name:            "architect-advisor",
					Description:     "Council advisor",
					Origin:          setup.AssetOriginExtension,
					ExtensionName:   "idea-ext",
					ExtensionSource: "workspace",
				},
				{
					Name:            "product-scout",
					Description:     "Extension reusable agent",
					Origin:          setup.AssetOriginExtension,
					ExtensionName:   "idea-ext",
					ExtensionSource: "workspace",
				},
			},
			Conflicts: []setup.CatalogConflict{
				{
					Kind:       setup.CatalogAssetKindSkill,
					Name:       "productize",
					Resolution: setup.CatalogConflictCoreWins,
					Winner:     setup.AssetRef{Origin: setup.AssetOriginBundled, Name: "productize"},
					Ignored: setup.AssetRef{
						Origin:          setup.AssetOriginExtension,
						Name:            "productize",
						ExtensionName:   "shadow-ext",
						ExtensionSource: "workspace",
					},
				},
			},
		}, nil
	}
	state.list = true

	cmd := &cobra.Command{Use: "setup"}
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetErr(&output)

	if err := state.run(cmd, nil); err != nil {
		t.Fatalf("run setup list: %v\noutput:\n%s", err, output.String())
	}

	required := []string{
		"Setup Skills",
		"[core]",
		"[workspace:idea-ext]",
		"Reusable Agents",
		"architect-advisor",
		"product-scout",
		"Warnings",
		`ignored extension skill "productize" from workspace:shadow-ext because the core skill wins`,
	}
	for _, snippet := range required {
		if !strings.Contains(output.String(), snippet) {
			t.Fatalf("expected setup --list output to include %q\noutput:\n%s", snippet, output.String())
		}
	}
}

func TestSetupRunYesUsesProjectScopeForReusableAgentsWhenGlobalFlagIsFalse(t *testing.T) {
	t.Parallel()

	state := newSetupCommandState()
	state.yes = true
	state.agentNames = []string{"codex"}
	state.loadCatalog = func(_ context.Context, _ setup.ResolverOptions) (setup.EffectiveCatalog, error) {
		return setup.EffectiveCatalog{
			Skills: []setup.Skill{{Name: "productize", Description: "Core workflow"}},
			ReusableAgents: []setup.ReusableAgent{
				{Name: "architect-advisor", Description: "Council advisor"},
			},
		}, nil
	}
	state.listAgents = func(setup.ResolverOptions) ([]setup.Agent, error) {
		return []setup.Agent{
			{
				Name:           "codex",
				DisplayName:    "Codex",
				ProjectRootDir: ".agents/skills",
				GlobalRootDir:  ".codex/skills",
				Universal:      true,
			},
		}, nil
	}
	state.detectAgents = func(setup.ResolverOptions) ([]setup.Agent, error) {
		return []setup.Agent{
			{
				Name:           "codex",
				DisplayName:    "Codex",
				ProjectRootDir: ".agents/skills",
				GlobalRootDir:  ".codex/skills",
				Universal:      true,
				Detected:       true,
			},
		}, nil
	}
	state.previewSkills = func(
		_ setup.ResolverOptions,
		skills []setup.Skill,
		agents []string,
		global bool,
		mode setup.InstallMode,
	) ([]setup.PreviewItem, error) {
		if global {
			t.Fatal("expected project scope for skill preview")
		}
		if mode != setup.InstallModeCopy {
			t.Fatalf("expected copy mode for single universal agent, got %q", mode)
		}
		if len(skills) != 1 || len(agents) != 1 {
			t.Fatalf("unexpected preview selection: skills=%d agents=%d", len(skills), len(agents))
		}
		return []setup.PreviewItem{
			{
				Skill:      skills[0],
				Agent:      setup.Agent{Name: "codex", DisplayName: "Codex"},
				TargetPath: ".agents/skills/productize",
			},
		}, nil
	}

	var previewCfg setup.ReusableAgentInstallConfig
	state.previewReusableAgents = func(cfg setup.ReusableAgentInstallConfig) ([]setup.ReusableAgentPreviewItem, error) {
		previewCfg = cfg
		return []setup.ReusableAgentPreviewItem{
			{
				ReusableAgent: cfg.ReusableAgents[0],
				TargetPath:    ".productize/agents/architect-advisor",
			},
		}, nil
	}

	state.installSkills = func(
		_ setup.ResolverOptions,
		skills []setup.Skill,
		agents []string,
		global bool,
		mode setup.InstallMode,
	) ([]setup.SuccessItem, []setup.FailureItem, error) {
		if global {
			t.Fatal("expected project scope for skill install")
		}
		return []setup.SuccessItem{
			{
				Skill: skills[0],
				Agent: setup.Agent{Name: agents[0], DisplayName: "Codex"},
				Path:  ".agents/skills/productize",
				Mode:  mode,
			},
		}, nil, nil
	}

	var installCfg setup.ReusableAgentInstallConfig
	state.installReusableAgents = func(
		cfg setup.ReusableAgentInstallConfig,
	) ([]setup.ReusableAgentSuccessItem, []setup.ReusableAgentFailureItem, error) {
		installCfg = cfg
		return []setup.ReusableAgentSuccessItem{
			{
				ReusableAgent: cfg.ReusableAgents[0],
				Path:          ".productize/agents/architect-advisor",
			},
		}, nil, nil
	}

	cmd := &cobra.Command{Use: "setup"}
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetErr(&output)
	cmd.Flags().Bool("global", false, "global")
	cmd.Flags().Bool("copy", false, "copy")

	if err := state.run(cmd, nil); err != nil {
		t.Fatalf("run setup: %v\noutput:\n%s", err, output.String())
	}
	if previewCfg.Global {
		t.Fatalf("expected reusable-agent preview to use project scope, got global=%t", previewCfg.Global)
	}
	if installCfg.Global {
		t.Fatalf("expected reusable-agent install to use project scope, got global=%t", installCfg.Global)
	}
	if len(installCfg.ReusableAgents) != 1 || installCfg.ReusableAgents[0].Name != "architect-advisor" {
		t.Fatalf("unexpected reusable-agent install config: %#v", installCfg)
	}
}

func TestSetupRunAllAgentsYesInstallsEverySupportedAgent(t *testing.T) {
	t.Parallel()

	state := newSetupCommandState()
	state.yes = true
	state.allAgents = true
	state.loadCatalog = func(_ context.Context, _ setup.ResolverOptions) (setup.EffectiveCatalog, error) {
		return setup.EffectiveCatalog{
			Skills: []setup.Skill{{Name: "productize", Description: "Core workflow"}},
		}, nil
	}
	state.listAgents = func(setup.ResolverOptions) ([]setup.Agent, error) {
		return []setup.Agent{
			{
				Name:           "codex",
				DisplayName:    "Codex",
				ProjectRootDir: ".agents/skills",
				GlobalRootDir:  ".codex/skills",
				Universal:      true,
			},
			{
				Name:           "opencode",
				DisplayName:    "OpenCode",
				ProjectRootDir: ".opencode/skills",
				GlobalRootDir:  ".opencode/skills",
			},
		}, nil
	}
	state.detectAgents = func(setup.ResolverOptions) ([]setup.Agent, error) {
		return nil, nil
	}
	state.previewSkills = func(
		_ setup.ResolverOptions,
		skills []setup.Skill,
		agents []string,
		_ bool,
		_ setup.InstallMode,
	) ([]setup.PreviewItem, error) {
		if got := strings.Join(agents, ","); got != "codex,opencode" {
			t.Fatalf("selected agents = %q, want codex,opencode", got)
		}
		return []setup.PreviewItem{
			{Skill: skills[0], Agent: setup.Agent{Name: agents[0], DisplayName: "Codex"}},
			{Skill: skills[0], Agent: setup.Agent{Name: agents[1], DisplayName: "OpenCode"}},
		}, nil
	}
	state.previewReusableAgents = func(setup.ReusableAgentInstallConfig) ([]setup.ReusableAgentPreviewItem, error) {
		return nil, nil
	}
	state.installSkills = func(
		_ setup.ResolverOptions,
		_ []setup.Skill,
		agents []string,
		_ bool,
		_ setup.InstallMode,
	) ([]setup.SuccessItem, []setup.FailureItem, error) {
		if got := strings.Join(agents, ","); got != "codex,opencode" {
			t.Fatalf("install agents = %q, want codex,opencode", got)
		}
		return nil, nil, nil
	}
	state.installReusableAgents = func(
		setup.ReusableAgentInstallConfig,
	) ([]setup.ReusableAgentSuccessItem, []setup.ReusableAgentFailureItem, error) {
		return nil, nil, nil
	}

	cmd := &cobra.Command{Use: "setup"}
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.Flags().Bool("global", false, "global")
	cmd.Flags().Bool("copy", false, "copy")

	if err := state.run(cmd, nil); err != nil {
		t.Fatalf("run setup --all-agents: %v", err)
	}
}

func TestSetupRunYesWithOpenCodeTargetsOnlyOpenCode(t *testing.T) {
	t.Parallel()

	state := newSetupCommandState()
	state.yes = true
	state.agentNames = []string{"opencode"}
	state.loadCatalog = func(_ context.Context, _ setup.ResolverOptions) (setup.EffectiveCatalog, error) {
		return setup.EffectiveCatalog{
			Skills: []setup.Skill{{Name: "productize", Description: "Core workflow"}},
		}, nil
	}
	state.listAgents = func(setup.ResolverOptions) ([]setup.Agent, error) {
		return []setup.Agent{
			{
				Name:           "codex",
				DisplayName:    "Codex",
				ProjectRootDir: ".agents/skills",
				GlobalRootDir:  ".codex/skills",
				Universal:      true,
			},
			{
				Name:           "opencode",
				DisplayName:    "OpenCode",
				ProjectRootDir: ".opencode/skills",
				GlobalRootDir:  ".opencode/skills",
			},
		}, nil
	}
	state.detectAgents = func(setup.ResolverOptions) ([]setup.Agent, error) {
		return []setup.Agent{
			{
				Name:           "codex",
				DisplayName:    "Codex",
				ProjectRootDir: ".agents/skills",
				GlobalRootDir:  ".codex/skills",
				Universal:      true,
			},
			{
				Name:           "opencode",
				DisplayName:    "OpenCode",
				ProjectRootDir: ".opencode/skills",
				GlobalRootDir:  ".opencode/skills",
			},
		}, nil
	}
	state.previewSkills = func(
		_ setup.ResolverOptions,
		skills []setup.Skill,
		agents []string,
		_ bool,
		_ setup.InstallMode,
	) ([]setup.PreviewItem, error) {
		if got := strings.Join(agents, ","); got != "opencode" {
			t.Fatalf("selected agents = %q, want opencode", got)
		}
		return []setup.PreviewItem{
			{Skill: skills[0], Agent: setup.Agent{Name: "opencode", DisplayName: "OpenCode"}},
		}, nil
	}
	state.previewReusableAgents = func(setup.ReusableAgentInstallConfig) ([]setup.ReusableAgentPreviewItem, error) {
		return nil, nil
	}
	state.installSkills = func(
		_ setup.ResolverOptions,
		_ []setup.Skill,
		agents []string,
		_ bool,
		_ setup.InstallMode,
	) ([]setup.SuccessItem, []setup.FailureItem, error) {
		if got := strings.Join(agents, ","); got != "opencode" {
			t.Fatalf("install agents = %q, want opencode", got)
		}
		return nil, nil, nil
	}
	state.installReusableAgents = func(
		setup.ReusableAgentInstallConfig,
	) ([]setup.ReusableAgentSuccessItem, []setup.ReusableAgentFailureItem, error) {
		return nil, nil, nil
	}

	cmd := &cobra.Command{Use: "setup"}
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.Flags().Bool("global", false, "global")
	cmd.Flags().Bool("copy", false, "copy")

	if err := state.run(cmd, nil); err != nil {
		t.Fatalf("run setup --agent opencode: %v", err)
	}
}

func TestSetupDoctorJSONIsReadOnlyAndReportsTargets(t *testing.T) {
	t.Parallel()

	state := newSetupCommandState()
	state.doctor = true
	state.format = "json"
	state.agentNames = []string{"codex"}
	state.loadCatalog = func(_ context.Context, _ setup.ResolverOptions) (setup.EffectiveCatalog, error) {
		return setup.EffectiveCatalog{
			Skills: []setup.Skill{
				{Name: "productize", Description: "Core workflow", Origin: setup.AssetOriginBundled},
			},
		}, nil
	}
	state.listAgents = func(setup.ResolverOptions) ([]setup.Agent, error) {
		return []setup.Agent{
			{
				Name:           "codex",
				DisplayName:    "Codex",
				ProjectRootDir: ".agents/skills",
				GlobalRootDir:  ".codex/skills",
				Universal:      true,
				Detected:       true,
			},
		}, nil
	}
	state.detectAgents = func(setup.ResolverOptions) ([]setup.Agent, error) {
		return []setup.Agent{
			{
				Name:           "codex",
				DisplayName:    "Codex",
				ProjectRootDir: ".agents/skills",
				GlobalRootDir:  ".codex/skills",
				Universal:      true,
				Detected:       true,
			},
		}, nil
	}
	state.installSkills = func(
		setup.ResolverOptions,
		[]setup.Skill,
		[]string,
		bool,
		setup.InstallMode,
	) ([]setup.SuccessItem, []setup.FailureItem, error) {
		t.Fatal("doctor must not install skills")
		return nil, nil, nil
	}
	state.installReusableAgents = func(
		setup.ReusableAgentInstallConfig,
	) ([]setup.ReusableAgentSuccessItem, []setup.ReusableAgentFailureItem, error) {
		t.Fatal("doctor must not install reusable agents")
		return nil, nil, nil
	}

	cmd := &cobra.Command{Use: "setup"}
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetErr(&output)

	if err := state.run(cmd, nil); err != nil {
		t.Fatalf("run setup doctor: %v\noutput:\n%s", err, output.String())
	}

	var report setupDoctorReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatalf("decode setup doctor JSON: %v\noutput:\n%s", err, output.String())
	}
	if len(report.SelectedAgents) != 1 || report.SelectedAgents[0].Name != "codex" {
		t.Fatalf("unexpected selected agents: %#v", report.SelectedAgents)
	}
	if len(report.SkillTargets) != 1 || report.SkillTargets[0].Name != "productize" {
		t.Fatalf("unexpected skill targets: %#v", report.SkillTargets)
	}
	if !strings.HasSuffix(report.CatalogPath, ".productize/catalog/skills.json") {
		t.Fatalf("unexpected catalog path: %q", report.CatalogPath)
	}
}

func TestSetupDoctorTextReportsTargets(t *testing.T) {
	t.Parallel()

	state := newSetupCommandState()
	state.doctor = true
	state.agentNames = []string{"codex"}
	state.loadCatalog = func(_ context.Context, _ setup.ResolverOptions) (setup.EffectiveCatalog, error) {
		return setup.EffectiveCatalog{
			Skills: []setup.Skill{
				{Name: "productize", Description: "Core workflow", Origin: setup.AssetOriginBundled},
			},
		}, nil
	}
	state.listAgents = func(setup.ResolverOptions) ([]setup.Agent, error) {
		return []setup.Agent{
			{
				Name:           "codex",
				DisplayName:    "Codex",
				ProjectRootDir: ".agents/skills",
				GlobalRootDir:  ".codex/skills",
				Universal:      true,
			},
		}, nil
	}
	state.detectAgents = func(setup.ResolverOptions) ([]setup.Agent, error) {
		return []setup.Agent{
			{
				Name:           "codex",
				DisplayName:    "Codex",
				ProjectRootDir: ".agents/skills",
				GlobalRootDir:  ".codex/skills",
				Universal:      true,
				Detected:       true,
			},
		}, nil
	}

	cmd := &cobra.Command{Use: "setup"}
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetErr(&output)

	if err := state.run(cmd, nil); err != nil {
		t.Fatalf("run setup doctor text: %v\noutput:\n%s", err, output.String())
	}
	for _, snippet := range []string{
		"Setup Doctor",
		"Detected Agents",
		"Selected Agents",
		"Skill Install Targets",
		"Reusable Agent Targets",
	} {
		if !strings.Contains(output.String(), snippet) {
			t.Fatalf("expected setup doctor text to include %q\noutput:\n%s", snippet, output.String())
		}
	}
}

func TestSetupDoctorGlobalScopeDoesNotAcceptCurrentProjectInstall(t *testing.T) {
	t.Parallel()

	projectDir := t.TempDir()
	homeDir := t.TempDir()
	resolver := setup.ResolverOptions{CWD: projectDir, HomeDir: homeDir}
	allSkills, err := setup.ListBundledSkills()
	if err != nil {
		t.Fatalf("list bundled skills: %v", err)
	}
	selectedSkills, err := setup.SelectSkills(allSkills, []string{"productize"})
	if err != nil {
		t.Fatalf("select productize skill: %v", err)
	}
	_, failures, err := setup.InstallSelectedSkills(
		resolver,
		selectedSkills,
		[]string{"codex"},
		false,
		setup.InstallModeCopy,
	)
	if err != nil || len(failures) != 0 {
		t.Fatalf("install project skill: err=%v failures=%#v", err, failures)
	}
	supported, err := setup.SupportedAgents(resolver)
	if err != nil {
		t.Fatalf("list supported agents: %v", err)
	}
	selectedAgents, err := setup.SelectAgents(supported, []string{"codex"})
	if err != nil {
		t.Fatalf("select codex: %v", err)
	}
	state := newSetupCommandState()
	report, err := state.buildDoctorReport(
		resolver,
		setup.EffectiveCatalog{Skills: selectedSkills},
		supported,
		selectedAgents,
		selectedAgents,
		true,
		setup.InstallModeCopy,
	)
	if err != nil {
		t.Fatalf("build global doctor report: %v", err)
	}
	if len(report.SkillTargets) != 1 {
		t.Fatalf("unexpected global skill targets: %#v", report.SkillTargets)
	}
	target := report.SkillTargets[0]
	if target.Scope != string(setup.InstallScopeGlobal) || target.State != string(setup.VerifyStateMissing) {
		t.Fatalf("project install satisfied global doctor request: %#v", target)
	}
}
