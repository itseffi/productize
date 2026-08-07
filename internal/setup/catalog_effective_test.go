package setup

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildEffectiveCatalogPrefersCoreAndHigherPrecedenceExtensions(t *testing.T) {
	t.Parallel()

	catalog := BuildEffectiveCatalog(
		[]Skill{
			{Name: "productize", Origin: AssetOriginBundled},
		},
		[]Skill{
			{
				Name:            "productize",
				Origin:          AssetOriginExtension,
				ExtensionName:   "shadow-core",
				ExtensionSource: "workspace",
			},
			{
				Name:            "idea-pack",
				Origin:          AssetOriginExtension,
				ExtensionName:   "user-idea",
				ExtensionSource: "user",
				ManifestPath:    "/tmp/user.json",
				ResolvedPath:    "/tmp/user/idea-pack",
			},
			{
				Name:            "idea-pack",
				Origin:          AssetOriginExtension,
				ExtensionName:   "workspace-idea",
				ExtensionSource: "workspace",
				ManifestPath:    "/tmp/workspace.json",
				ResolvedPath:    "/tmp/workspace/idea-pack",
			},
		},
		nil,
		[]ReusableAgent{
			{
				Name:            "architect-advisor",
				Origin:          AssetOriginExtension,
				ExtensionName:   "shadow-agent",
				ExtensionSource: "workspace",
			},
			{
				Name:            "product-scout",
				Origin:          AssetOriginExtension,
				ExtensionName:   "workspace-idea",
				ExtensionSource: "workspace",
			},
		},
	)

	if got := skillNames(catalog.Skills); len(got) != 2 || got[0] != "productize" || got[1] != "idea-pack" {
		t.Fatalf("unexpected effective skill names: %#v", got)
	}
	if catalog.Skills[1].ExtensionName != "workspace-idea" {
		t.Fatalf("expected workspace extension to win idea-pack, got %q", catalog.Skills[1].ExtensionName)
	}
	if got := reusableAgentNames(
		t,
		catalog.ReusableAgents,
	); len(got) != 2 || got[0] != "architect-advisor" ||
		got[1] != "product-scout" {
		t.Fatalf("unexpected effective reusable-agent names: %#v", got)
	}
	if len(catalog.Conflicts) != 2 {
		t.Fatalf("len(Conflicts) = %d, want 2", len(catalog.Conflicts))
	}
}

func reusableAgentNames(t *testing.T, reusableAgents []ReusableAgent) []string {
	t.Helper()

	names := make([]string, 0, len(reusableAgents))
	for i := range reusableAgents {
		names = append(names, reusableAgents[i].Name)
	}
	return names
}

func TestInstallSelectedSkillsCopiesBundledAndExtensionSkills(t *testing.T) {
	t.Parallel()

	bundle := newTestBundle(t, map[string]string{
		"productize/SKILL.md": "---\nname: productize\ndescription: Core workflow\n---\n",
	})
	bundledSkills, err := ListSkills(bundle)
	if err != nil {
		t.Fatalf("list bundled skills: %v", err)
	}

	extensionDir := writeExtensionSkillPack(t, t.TempDir(), "idea-pack", map[string]string{
		"references/notes.md": "# Notes\n",
	})
	extensionSkills, err := ListExtensionSkills([]SkillPackSource{
		{
			ExtensionName:   "idea-ext",
			ExtensionSource: "workspace",
			ManifestPath:    filepath.Join(t.TempDir(), "extension.json"),
			ResolvedPath:    extensionDir,
		},
	})
	if err != nil {
		t.Fatalf("list extension skills: %v", err)
	}

	projectDir := t.TempDir()
	homeDir := t.TempDir()
	successes, failures, err := InstallSelectedSkills(
		ResolverOptions{CWD: projectDir, HomeDir: homeDir},
		append(bundledSkills, extensionSkills...),
		[]string{"codex"},
		false,
		InstallModeCopy,
	)
	if err != nil {
		t.Fatalf("install selected skills: %v", err)
	}
	if len(failures) != 0 {
		t.Fatalf("expected no failures, got %#v", failures)
	}
	if len(successes) != 2 {
		t.Fatalf("expected 2 successes, got %#v", successes)
	}

	assertFileExists(t, filepath.Join(projectDir, ".agents", "skills", "productize", "SKILL.md"))
	assertFileExists(t, filepath.Join(projectDir, ".agents", "skills", "idea-pack", "SKILL.md"))
	assertFileExists(t, filepath.Join(projectDir, ".agents", "skills", "idea-pack", "references", "notes.md"))
}

func TestPreviewSelectedSkillsDeduplicatesSharedPhysicalTargets(t *testing.T) {
	t.Parallel()

	bundle := newTestBundle(t, map[string]string{
		"productize/SKILL.md": "---\nname: productize\ndescription: Core workflow\n---\n",
	})
	skills, err := ListSkills(bundle)
	if err != nil {
		t.Fatalf("list bundled skills: %v", err)
	}

	items, err := PreviewSelectedSkills(
		ResolverOptions{CWD: t.TempDir(), HomeDir: t.TempDir()},
		skills,
		[]string{"codex", "opencode"},
		false,
		InstallModeCopy,
	)
	if err != nil {
		t.Fatalf("preview selected skills: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected one physical target, got %#v", items)
	}
	if got := strings.Join(items[0].AgentNames, ","); got != "codex,opencode" {
		t.Fatalf("shared target agents = %q, want codex,opencode", got)
	}
}
