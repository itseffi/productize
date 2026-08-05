package cli

import (
	"context"
	"fmt"
	"io"

	core "github.com/itseffi/productize/internal/core"
	"github.com/itseffi/productize/internal/core/workspace"
	"github.com/spf13/cobra"
)

type initExistingCommandState struct {
	dryRun       bool
	force        bool
	excludes     []string
	outputFormat string
	adoptFn      func(context.Context, core.ProjectAdoptionConfig) (*core.ProjectAdoptionResult, error)
}

func newInitCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:          "init",
		Short:        "Initialize Productize project context",
		SilenceUsage: true,
		Args:         cobra.NoArgs,
	}
	cmd.AddCommand(newInitExistingCommand())
	return cmd
}

func newInitExistingCommand() *cobra.Command {
	state := &initExistingCommandState{
		adoptFn: core.AdoptExistingProject,
	}
	cmd := &cobra.Command{
		Use:          "existing [path]",
		Short:        "Adopt an existing repository into Productize project knowledge",
		SilenceUsage: true,
		Args:         cobra.MaximumNArgs(1),
		Long: `Scan an existing repository and write durable Productize project knowledge
under .productize/project. The command is deterministic and does not invoke an AI model.`,
		Example: `  productize init existing
  productize init existing ../my-app --dry-run
  productize init existing --format json
  productize init existing --force`,
		RunE: state.run,
	}
	cmd.Flags().BoolVar(&state.dryRun, "dry-run", false, "Preview generated project knowledge without writing files")
	cmd.Flags().BoolVar(&state.force, "force", false, "Overwrite existing unmarked project knowledge files")
	cmd.Flags().StringSliceVar(&state.excludes, "exclude", nil, "Exclude a repository path pattern (repeatable)")
	cmd.Flags().StringVar(&state.outputFormat, "format", operatorOutputFormatText, "Output format: text or json")
	return cmd
}

func (s *initExistingCommandState) run(cmd *cobra.Command, args []string) error {
	ctx, stop := signalCommandContext(cmd)
	defer stop()

	format, err := normalizeOperatorOutputFormat(s.outputFormat)
	if err != nil {
		return withExitCode(1, err)
	}

	rootResolution, err := resolveInitExistingRoot(ctx, args)
	if err != nil {
		return withExitCode(2, err)
	}

	adoptFn := s.adoptFn
	if adoptFn == nil {
		adoptFn = core.AdoptExistingProject
	}
	result, err := adoptFn(ctx, core.ProjectAdoptionConfig{
		WorkspaceRoot: rootResolution.Root,
		Excludes:      append([]string(nil), s.excludes...),
		DryRun:        s.dryRun,
		Force:         s.force,
	})
	if err != nil {
		return withExitCode(1, err)
	}
	return writeInitExistingOutput(cmd, format, s.dryRun, rootResolution, result)
}

func resolveInitExistingRoot(ctx context.Context, args []string) (workspace.ProjectRootResolution, error) {
	explicitPath := ""
	if len(args) > 0 {
		explicitPath = args[0]
	}
	resolution, err := workspace.ResolveProjectRoot(ctx, explicitPath)
	if err != nil {
		return workspace.ProjectRootResolution{}, fmt.Errorf("resolve project root: %w", err)
	}
	return resolution, nil
}

func writeInitExistingOutput(
	cmd *cobra.Command,
	format string,
	dryRun bool,
	rootResolution workspace.ProjectRootResolution,
	result *core.ProjectAdoptionResult,
) error {
	if result == nil {
		return nil
	}
	if format == operatorOutputFormatJSON {
		return writeOperatorJSON(cmd.OutOrStdout(), struct {
			*core.ProjectAdoptionResult
			RootResolution workspace.ProjectRootResolution `json:"root_resolution"`
		}{
			ProjectAdoptionResult: result,
			RootResolution:        rootResolution,
		})
	}

	out := cmd.OutOrStdout()
	if _, err := fmt.Fprintf(out, "Project root: %s\n", result.WorkspaceRoot); err != nil {
		return fmt.Errorf("write project adoption output: %w", err)
	}
	if _, err := fmt.Fprintf(
		out,
		"Root resolution: %s (%s)\n",
		rootResolution.Reason,
		rootResolution.Marker,
	); err != nil {
		return fmt.Errorf("write project adoption output: %w", err)
	}
	if _, err := fmt.Fprintf(out, "Project knowledge: %s\n", result.ProjectDir); err != nil {
		return fmt.Errorf("write project adoption output: %w", err)
	}
	if dryRun {
		if _, err := fmt.Fprintln(out, "Dry run: true"); err != nil {
			return fmt.Errorf("write project adoption output: %w", err)
		}
	}
	if err := writePathList(out, "Created", result.Created); err != nil {
		return err
	}
	if err := writePathList(out, "Updated", result.Updated); err != nil {
		return err
	}
	if err := writePathList(out, "Skipped", result.Skipped); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "Promoted ADRs: %d\n", result.PromotedADRs); err != nil {
		return fmt.Errorf("write project adoption output: %w", err)
	}
	if _, err := fmt.Fprintf(out, "Promoted memory items: %d\n", result.PromotedMemoryItems); err != nil {
		return fmt.Errorf("write project adoption output: %w", err)
	}
	if err := writePathList(out, "Warnings", result.Warnings); err != nil {
		return err
	}
	return nil
}

func writePathList(out io.Writer, title string, values []string) error {
	if len(values) == 0 {
		return nil
	}
	if _, err := fmt.Fprintf(out, "%s:\n", title); err != nil {
		return fmt.Errorf("write %s list heading: %w", title, err)
	}
	for _, value := range values {
		if _, err := fmt.Fprintf(out, "- %s\n", value); err != nil {
			return fmt.Errorf("write %s list item: %w", title, err)
		}
	}
	return nil
}
