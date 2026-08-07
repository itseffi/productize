package setup

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallSelectedSkillsRecordsDeduplicatedOwnership(t *testing.T) {
	t.Parallel()

	bundle := newTestBundle(t, map[string]string{
		"productize/SKILL.md": "---\nname: productize\ndescription: Core workflow\n---\n",
	})
	skills, err := ListSkills(bundle)
	if err != nil {
		t.Fatalf("list skills: %v", err)
	}
	projectDir := t.TempDir()
	options := ResolverOptions{CWD: projectDir, HomeDir: t.TempDir()}

	successes, failures, err := InstallSelectedSkills(
		options,
		skills,
		[]string{"codex", "opencode"},
		false,
		InstallModeCopy,
	)
	if err != nil {
		t.Fatalf("install selected skills: %v", err)
	}
	if len(failures) != 0 || len(successes) != 1 {
		t.Fatalf("unexpected install results: successes=%#v failures=%#v", successes, failures)
	}

	manifestPath, err := OwnershipManifestPath(options, false)
	if err != nil {
		t.Fatalf("resolve ownership manifest path: %v", err)
	}
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read ownership manifest: %v", err)
	}
	var manifest OwnershipManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatalf("decode ownership manifest: %v", err)
	}
	if manifest.SchemaVersion != 1 || len(manifest.Entries) != 2 {
		t.Fatalf("unexpected ownership manifest: %#v", manifest)
	}
	if manifest.Entries[0].Agent != "codex" || manifest.Entries[1].Agent != "opencode" {
		t.Fatalf("unexpected ownership agents: %#v", manifest.Entries)
	}
	for _, entry := range manifest.Entries {
		if entry.Target != ".agents/skills/productize" || entry.Checksum == "" {
			t.Fatalf("unexpected ownership entry: %#v", entry)
		}
	}
}

func TestCleanupRemovesManagedTargetsAndPreservesRetainedAgent(t *testing.T) {
	t.Parallel()

	bundle := newTestBundle(t, map[string]string{
		"productize/SKILL.md": "---\nname: productize\ndescription: Core workflow\n---\n",
	})
	skills, err := ListSkills(bundle)
	if err != nil {
		t.Fatalf("list skills: %v", err)
	}
	projectDir := t.TempDir()
	options := ResolverOptions{CWD: projectDir, HomeDir: t.TempDir()}
	for _, agentName := range []string{"codex", "claude-code"} {
		_, failures, installErr := InstallSelectedSkills(
			options,
			skills,
			[]string{agentName},
			false,
			InstallModeCopy,
		)
		if installErr != nil || len(failures) != 0 {
			t.Fatalf("install %s: err=%v failures=%#v", agentName, installErr, failures)
		}
	}

	plan, err := PlanCleanup(CleanupConfig{
		ResolverOptions: options,
		Skills:          skills,
		KeepAgentNames:  []string{"claude-code"},
	})
	if err != nil {
		t.Fatalf("plan cleanup: %v", err)
	}
	if len(plan.RemovalCandidates) != 1 || !strings.Contains(plan.RemovalCandidates[0].Path, ".agents/skills") {
		t.Fatalf("unexpected cleanup candidates: %#v", plan.RemovalCandidates)
	}

	result, err := ApplyCleanup(context.Background(), plan)
	if err != nil {
		t.Fatalf("apply cleanup: %v", err)
	}
	if len(result.Removed) != 1 {
		t.Fatalf("unexpected removed targets: %#v", result.Removed)
	}
	assertPathMissing(t, filepath.Join(projectDir, ".agents", "skills", "productize"))
	assertPathMissing(t, filepath.Join(projectDir, ".agents", "skills"))
	assertFileExists(t, filepath.Join(projectDir, ".claude", "skills", "productize", "SKILL.md"))

	rerun, err := PlanCleanup(CleanupConfig{
		ResolverOptions: options,
		Skills:          skills,
		KeepAgentNames:  []string{"claude-code"},
	})
	if err != nil {
		t.Fatalf("plan idempotent cleanup rerun: %v", err)
	}
	if len(rerun.RemovalCandidates) != 0 || rerun.HasManagedTargets {
		t.Fatalf("cleanup rerun was not idempotent: %#v", rerun)
	}
}

func TestCleanupRetainsSharedUniversalRoot(t *testing.T) {
	t.Parallel()

	bundle := newTestBundle(t, map[string]string{
		"productize/SKILL.md": "---\nname: productize\ndescription: Core workflow\n---\n",
	})
	skills, err := ListSkills(bundle)
	if err != nil {
		t.Fatalf("list skills: %v", err)
	}
	projectDir := t.TempDir()
	options := ResolverOptions{CWD: projectDir, HomeDir: t.TempDir()}
	_, failures, err := InstallSelectedSkills(options, skills, []string{"codex"}, false, InstallModeCopy)
	if err != nil || len(failures) != 0 {
		t.Fatalf("install codex: err=%v failures=%#v", err, failures)
	}

	plan, err := PlanCleanup(CleanupConfig{
		ResolverOptions: options,
		Skills:          skills,
		KeepAgentNames:  []string{"opencode"},
	})
	if err != nil {
		t.Fatalf("plan shared-root cleanup: %v", err)
	}
	if len(plan.RemovalCandidates) != 0 || len(plan.RetainedDirectories) != 1 ||
		plan.RetainedDirectories[0] != filepath.Join(projectDir, ".agents", "skills") {
		t.Fatalf("shared universal root was not retained: %#v", plan)
	}
}

func TestCleanupRemovesManagedSymlinkWithoutRemovingRetainedCanonicalRoot(t *testing.T) {
	t.Parallel()

	bundle := newTestBundle(t, map[string]string{
		"productize/SKILL.md": "---\nname: productize\ndescription: Core workflow\n---\n",
	})
	skills, err := ListSkills(bundle)
	if err != nil {
		t.Fatalf("list skills: %v", err)
	}
	projectDir := t.TempDir()
	options := ResolverOptions{CWD: projectDir, HomeDir: t.TempDir()}
	_, failures, err := InstallSelectedSkills(
		options,
		skills,
		[]string{"codex", "claude-code"},
		false,
		InstallModeSymlink,
	)
	if err != nil || len(failures) != 0 {
		t.Fatalf("install symlink fixture: err=%v failures=%#v", err, failures)
	}
	claudePath := filepath.Join(projectDir, ".claude", "skills", "productize")
	info, err := os.Lstat(claudePath)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected managed Claude symlink: info=%v err=%v", info, err)
	}

	plan, err := PlanCleanup(CleanupConfig{
		ResolverOptions: options,
		Skills:          skills,
		KeepAgentNames:  []string{"codex"},
	})
	if err != nil {
		t.Fatalf("plan managed symlink cleanup: %v", err)
	}
	if len(plan.RemovalCandidates) != 1 || plan.RemovalCandidates[0].Path != claudePath ||
		plan.RemovalCandidates[0].Mode != InstallModeSymlink {
		t.Fatalf("unexpected managed symlink candidates: %#v", plan.RemovalCandidates)
	}
	if _, err := ApplyCleanup(context.Background(), plan); err != nil {
		t.Fatalf("apply managed symlink cleanup: %v", err)
	}
	assertPathMissing(t, claudePath)
	assertFileExists(t, filepath.Join(projectDir, ".agents", "skills", "productize", "SKILL.md"))
}

func TestCleanupRemovesLegacyExactCopyAndBrokenExpectedSymlink(t *testing.T) {
	t.Parallel()

	bundle := newTestBundle(t, map[string]string{
		"productize/SKILL.md": "---\nname: productize\ndescription: Core workflow\n---\n",
	})
	skills, err := ListSkills(bundle)
	if err != nil {
		t.Fatalf("list skills: %v", err)
	}
	projectDir := t.TempDir()
	options := ResolverOptions{CWD: projectDir, HomeDir: t.TempDir()}
	_, failures, err := InstallSelectedSkills(options, skills, []string{"codex"}, false, InstallModeCopy)
	if err != nil || len(failures) != 0 {
		t.Fatalf("install legacy fixture: err=%v failures=%#v", err, failures)
	}
	manifestPath, err := OwnershipManifestPath(options, false)
	if err != nil {
		t.Fatalf("resolve ownership manifest: %v", err)
	}
	if err := os.Remove(manifestPath); err != nil {
		t.Fatalf("remove ownership manifest for legacy fixture: %v", err)
	}
	brokenLink := filepath.Join(projectDir, ".claude", "skills", "productize")
	if err := os.MkdirAll(filepath.Dir(brokenLink), 0o755); err != nil {
		t.Fatalf("create legacy symlink parent: %v", err)
	}
	expectedCanonical := filepath.Join(projectDir, ".agents", "skills", "productize")
	if err := os.Symlink(expectedCanonical, brokenLink); err != nil {
		t.Fatalf("create legacy managed symlink: %v", err)
	}
	if err := os.RemoveAll(expectedCanonical); err != nil {
		t.Fatalf("break legacy managed symlink: %v", err)
	}

	plan, err := PlanCleanup(CleanupConfig{
		ResolverOptions: options,
		Skills:          skills,
		KeepAgentNames:  []string{"droid"},
	})
	if err != nil {
		t.Fatalf("plan legacy cleanup: %v", err)
	}
	if len(plan.RemovalCandidates) != 1 || plan.RemovalCandidates[0].Ownership != "legacy" ||
		plan.RemovalCandidates[0].Mode != InstallModeSymlink {
		t.Fatalf("broken expected symlink was not a safe legacy candidate: %#v", plan.RemovalCandidates)
	}
	if _, err := ApplyCleanup(context.Background(), plan); err != nil {
		t.Fatalf("apply legacy cleanup: %v", err)
	}
	assertPathMissing(t, brokenLink)
}

func TestCleanupRemovesLegacyByteIdenticalCopy(t *testing.T) {
	t.Parallel()

	bundle := newTestBundle(t, map[string]string{
		"productize/SKILL.md": "---\nname: productize\ndescription: Core workflow\n---\n",
	})
	skills, err := ListSkills(bundle)
	if err != nil {
		t.Fatalf("list skills: %v", err)
	}
	projectDir := t.TempDir()
	options := ResolverOptions{CWD: projectDir, HomeDir: t.TempDir()}
	_, failures, err := InstallSelectedSkills(options, skills, []string{"droid"}, false, InstallModeCopy)
	if err != nil || len(failures) != 0 {
		t.Fatalf("install legacy copy fixture: err=%v failures=%#v", err, failures)
	}
	manifestPath, err := OwnershipManifestPath(options, false)
	if err != nil {
		t.Fatalf("resolve ownership manifest: %v", err)
	}
	if err := os.Remove(manifestPath); err != nil {
		t.Fatalf("remove ownership manifest for legacy fixture: %v", err)
	}

	plan, err := PlanCleanup(CleanupConfig{
		ResolverOptions: options,
		Skills:          skills,
		KeepAgentNames:  []string{"claude-code"},
	})
	if err != nil {
		t.Fatalf("plan legacy copy cleanup: %v", err)
	}
	if len(plan.RemovalCandidates) != 1 || plan.RemovalCandidates[0].Ownership != "legacy" ||
		plan.RemovalCandidates[0].Mode != InstallModeCopy {
		t.Fatalf("byte-identical copy was not a safe legacy candidate: %#v", plan.RemovalCandidates)
	}
	if _, err := ApplyCleanup(context.Background(), plan); err != nil {
		t.Fatalf("apply legacy copy cleanup: %v", err)
	}
	assertPathMissing(t, filepath.Join(projectDir, ".factory", "skills", "productize"))
}

func TestCleanupGlobalScopeLeavesProjectInstallUntouched(t *testing.T) {
	t.Parallel()

	bundle := newTestBundle(t, map[string]string{
		"productize/SKILL.md": "---\nname: productize\ndescription: Core workflow\n---\n",
	})
	skills, err := ListSkills(bundle)
	if err != nil {
		t.Fatalf("list skills: %v", err)
	}
	projectDir := t.TempDir()
	homeDir := t.TempDir()
	options := ResolverOptions{CWD: projectDir, HomeDir: homeDir}
	for _, global := range []bool{false, true} {
		_, failures, installErr := InstallSelectedSkills(
			options,
			skills,
			[]string{"codex"},
			global,
			InstallModeCopy,
		)
		if installErr != nil || len(failures) != 0 {
			t.Fatalf("install global=%t: err=%v failures=%#v", global, installErr, failures)
		}
	}

	plan, err := PlanCleanup(CleanupConfig{
		ResolverOptions: options,
		Skills:          skills,
		KeepAgentNames:  []string{"claude-code"},
		Global:          true,
	})
	if err != nil {
		t.Fatalf("plan global cleanup: %v", err)
	}
	if _, err := ApplyCleanup(context.Background(), plan); err != nil {
		t.Fatalf("apply global cleanup: %v", err)
	}
	assertPathMissing(t, filepath.Join(homeDir, ".agents", "skills", "productize"))
	assertFileExists(t, filepath.Join(projectDir, ".agents", "skills", "productize", "SKILL.md"))
}

func TestCleanupReportsPartialOperationalFailure(t *testing.T) {
	t.Parallel()

	bundle := newTestBundle(t, map[string]string{
		"productize/SKILL.md": "---\nname: productize\ndescription: Core workflow\n---\n",
	})
	skills, err := ListSkills(bundle)
	if err != nil {
		t.Fatalf("list skills: %v", err)
	}
	projectDir := t.TempDir()
	options := ResolverOptions{CWD: projectDir, HomeDir: t.TempDir()}
	for _, agentName := range []string{"codex", "droid"} {
		_, failures, installErr := InstallSelectedSkills(
			options,
			skills,
			[]string{agentName},
			false,
			InstallModeCopy,
		)
		if installErr != nil || len(failures) != 0 {
			t.Fatalf("install %s: err=%v failures=%#v", agentName, installErr, failures)
		}
	}
	plan, err := PlanCleanup(CleanupConfig{
		ResolverOptions: options,
		Skills:          skills,
		KeepAgentNames:  []string{"claude-code"},
	})
	if err != nil {
		t.Fatalf("plan partial cleanup: %v", err)
	}
	if len(plan.RemovalCandidates) != 2 {
		t.Fatalf("expected two cleanup candidates, got %#v", plan.RemovalCandidates)
	}
	failingPath := plan.RemovalCandidates[0].Path
	if err := os.RemoveAll(failingPath); err != nil {
		t.Fatalf("replace cleanup candidate: %v", err)
	}
	if err := os.WriteFile(failingPath, []byte("user file\n"), 0o600); err != nil {
		t.Fatalf("write replacement user file: %v", err)
	}

	result, err := ApplyCleanup(context.Background(), plan)
	if err == nil {
		t.Fatal("expected partial cleanup failure")
	}
	if len(result.Removed) != 1 || len(result.Failed) != 1 {
		t.Fatalf("unexpected partial cleanup result: %#v", result)
	}
	assertFileExists(t, failingPath)
}

func TestCleanupPreservesDriftedAndUnknownContent(t *testing.T) {
	t.Parallel()

	bundle := newTestBundle(t, map[string]string{
		"productize/SKILL.md": "---\nname: productize\ndescription: Core workflow\n---\n",
	})
	skills, err := ListSkills(bundle)
	if err != nil {
		t.Fatalf("list skills: %v", err)
	}
	projectDir := t.TempDir()
	options := ResolverOptions{CWD: projectDir, HomeDir: t.TempDir()}
	_, failures, err := InstallSelectedSkills(options, skills, []string{"codex"}, false, InstallModeCopy)
	if err != nil || len(failures) != 0 {
		t.Fatalf("install codex: err=%v failures=%#v", err, failures)
	}
	driftedPath := filepath.Join(projectDir, ".agents", "skills", "productize", "SKILL.md")
	if err := os.WriteFile(driftedPath, []byte("user changes\n"), 0o644); err != nil {
		t.Fatalf("write drifted skill: %v", err)
	}
	unknownPath := filepath.Join(projectDir, ".agents", "skills", "personal-skill")
	if err := os.MkdirAll(unknownPath, 0o755); err != nil {
		t.Fatalf("create unknown skill: %v", err)
	}

	plan, err := PlanCleanup(CleanupConfig{
		ResolverOptions: options,
		Skills:          skills,
		KeepAgentNames:  []string{"claude-code"},
	})
	if err != nil {
		t.Fatalf("plan cleanup: %v", err)
	}
	if len(plan.RemovalCandidates) != 0 || len(plan.Skipped) != 2 || !plan.NeedsReview {
		t.Fatalf("unexpected conservative cleanup plan: %#v", plan)
	}

	result, err := ApplyCleanup(context.Background(), plan)
	if err != nil {
		t.Fatalf("apply cleanup: %v", err)
	}
	if len(result.Removed) != 0 {
		t.Fatalf("cleanup removed preserved content: %#v", result.Removed)
	}
	assertFileExists(t, driftedPath)
	if _, err := os.Stat(unknownPath); err != nil {
		t.Fatalf("unknown skill was not preserved: %v", err)
	}
}

func TestCleanupDryRunIsPure(t *testing.T) {
	t.Parallel()

	bundle := newTestBundle(t, map[string]string{
		"productize/SKILL.md": "---\nname: productize\ndescription: Core workflow\n---\n",
	})
	skills, err := ListSkills(bundle)
	if err != nil {
		t.Fatalf("list skills: %v", err)
	}
	projectDir := t.TempDir()
	options := ResolverOptions{CWD: projectDir, HomeDir: t.TempDir()}
	_, failures, err := InstallSelectedSkills(options, skills, []string{"codex"}, false, InstallModeCopy)
	if err != nil || len(failures) != 0 {
		t.Fatalf("install codex: err=%v failures=%#v", err, failures)
	}

	plan, err := PlanCleanup(CleanupConfig{
		ResolverOptions: options,
		Skills:          skills,
		KeepAgentNames:  []string{"claude-code"},
		DryRun:          true,
	})
	if err != nil {
		t.Fatalf("plan cleanup: %v", err)
	}
	result, err := ApplyCleanup(context.Background(), plan)
	if err != nil {
		t.Fatalf("apply dry-run cleanup: %v", err)
	}
	if len(result.Removed) != 0 {
		t.Fatalf("dry-run removed targets: %#v", result.Removed)
	}
	assertFileExists(t, filepath.Join(projectDir, ".agents", "skills", "productize", "SKILL.md"))
}

func assertPathMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be missing, got %v", path, err)
	}
}
