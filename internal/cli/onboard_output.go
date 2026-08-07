package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"
)

func writeOnboardOutput(cmd *cobra.Command, format string, result *onboardResult) error {
	if format == operatorOutputFormatJSON {
		if err := writeOperatorJSON(cmd.OutOrStdout(), result); err != nil {
			return fmt.Errorf("write onboarding JSON: %w", err)
		}
		return nil
	}
	return writeOnboardText(cmd.OutOrStdout(), result)
}

func writeOnboardText(out io.Writer, result *onboardResult) error {
	lines := []string{
		"Existing-project onboarding",
		"Status: " + string(result.Status),
		fmt.Sprintf("Dry run: %t", result.DryRun),
		"Workspace root: " + result.WorkspaceRoot,
		fmt.Sprintf(
			"Root resolution: %s (%s)",
			result.RootResolution.Reason,
			result.RootResolution.Marker,
		),
		fmt.Sprintf(
			"Inventory: %d files, %d units, %d commands, checksum %s",
			result.Inventory.FilesDetected,
			result.Inventory.UnitsDetected,
			result.Inventory.CommandsDetected,
			result.Inventory.Checksum,
		),
		"Knowledge: " + string(result.Knowledge.Status),
		"Setup: " + string(result.Setup.Status),
		fmt.Sprintf(
			"Workspace registration: %s (%s)",
			result.WorkspaceRegistration.Status,
			result.WorkspaceRegistration.Action,
		),
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(out, line); err != nil {
			return fmt.Errorf("write onboarding output: %w", err)
		}
	}
	if len(result.Setup.OverwriteTargets) > 0 {
		if _, err := fmt.Fprintln(out, "Setup overwrite targets:"); err != nil {
			return fmt.Errorf("write onboarding output: %w", err)
		}
		for _, target := range result.Setup.OverwriteTargets {
			if _, err := fmt.Fprintln(out, "- "+target); err != nil {
				return fmt.Errorf("write onboarding output: %w", err)
			}
		}
	}
	if err := printSetupDirectorySummary(out, result.Setup.DirectorySummary, ""); err != nil {
		return fmt.Errorf("write onboarding setup directory summary: %w", err)
	}
	if err := writeOnboardDiagnostics(out, result.Diagnostics); err != nil {
		return err
	}
	return writeOnboardNextActions(out, result.NextActions)
}

func writeOnboardDiagnostics(out io.Writer, diagnostics []onboardDiagnostic) error {
	if len(diagnostics) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(out, "Diagnostics:"); err != nil {
		return fmt.Errorf("write onboarding diagnostics heading: %w", err)
	}
	for i := range diagnostics {
		diagnostic := diagnostics[i]
		path := ""
		if diagnostic.Path != "" {
			path = " " + diagnostic.Path
		}
		if _, err := fmt.Fprintf(
			out,
			"- [%s] %s%s: %s\n",
			diagnostic.Severity,
			diagnostic.Code,
			path,
			diagnostic.Message,
		); err != nil {
			return fmt.Errorf("write onboarding diagnostic: %w", err)
		}
	}
	return nil
}

func writeOnboardNextActions(out io.Writer, actions []onboardNextAction) error {
	if len(actions) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(out, "Next actions:"); err != nil {
		return fmt.Errorf("write onboarding next-actions heading: %w", err)
	}
	for i := range actions {
		action := actions[i]
		value := action.Command
		if value == "" {
			value = action.Path
		}
		if _, err := fmt.Fprintf(out, "- %s: %s (%s)\n", action.Type, value, action.Description); err != nil {
			return fmt.Errorf("write onboarding next action: %w", err)
		}
	}
	return nil
}

func printOnboardPlan(cmd *cobra.Command, result *onboardResult) error {
	out := cmd.OutOrStdout()
	if _, err := fmt.Fprintln(out, "Onboarding Plan"); err != nil {
		return fmt.Errorf("write onboarding plan: %w", err)
	}
	lines := []string{
		"  Workspace: " + result.WorkspaceRoot,
		fmt.Sprintf(
			"  Knowledge: %d create, %d update, %d current",
			len(result.Knowledge.Created),
			len(result.Knowledge.Updated),
			len(result.Knowledge.Unchanged),
		),
		fmt.Sprintf(
			"  Setup: %s (%d change%s)",
			result.Setup.Status,
			result.Setup.Changes,
			pluralSuffix(result.Setup.Changes),
		),
		fmt.Sprintf(
			"  Workspace registration: %s (%s, name %q)",
			result.WorkspaceRegistration.Status,
			result.WorkspaceRegistration.Action,
			result.WorkspaceRegistration.RequestedName,
		),
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(out, line); err != nil {
			return fmt.Errorf("write onboarding plan: %w", err)
		}
	}
	if err := printSetupDirectorySummary(out, result.Setup.DirectorySummary, "  "); err != nil {
		return fmt.Errorf("write onboarding setup directory summary: %w", err)
	}
	if len(result.Setup.OverwriteTargets) > 0 {
		if _, err := fmt.Fprintln(out, "  Setup overwrite targets:"); err != nil {
			return fmt.Errorf("write onboarding plan: %w", err)
		}
		for _, target := range result.Setup.OverwriteTargets {
			if _, err := fmt.Fprintln(out, "    - "+target); err != nil {
				return fmt.Errorf("write onboarding plan: %w", err)
			}
		}
	}
	return nil
}

func pluralSuffix(count int) string {
	if count == 1 {
		return ""
	}
	return "s"
}
