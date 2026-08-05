package run

import (
	"context"

	internal "github.com/itseffi/productize/internal/core/run/internal/taskworktree"
)

// Task-worktree lifecycle aliases expose the focused implementation to the
// daemon without widening the nested internal package's import boundary.
type (
	Options                  = internal.Options
	RepositoryState          = internal.RepositoryState
	TaskLayout               = internal.TaskLayout
	Layout                   = internal.Layout
	Lifecycle                = internal.Lifecycle
	CheckoutResult           = internal.CheckoutResult
	CommitResult             = internal.CommitResult
	IntegrationCommitResult  = internal.IntegrationCommitResult
	MergeResult              = internal.MergeResult
	MergeConflictError       = internal.MergeConflictError
	TaskMemoryIsolationError = internal.TaskMemoryIsolationError
	FinalizeResult           = internal.FinalizeResult
	TaskOutcome              = internal.TaskOutcome
	CleanupResult            = internal.CleanupResult
)

const (
	// TaskSucceeded allows cleanup of a clean, merged task worktree.
	TaskSucceeded = internal.TaskSucceeded
	// TaskFailed retains a task worktree for diagnosis.
	TaskFailed = internal.TaskFailed
	// TaskConflicted retains a task worktree for conflict resolution.
	TaskConflicted = internal.TaskConflicted
)

var (
	// ErrDirtyWorkspace indicates that a caller-owned checkout has local changes.
	ErrDirtyWorkspace = internal.ErrDirtyWorkspace
	// ErrDetachedHEAD indicates that the original checkout is not on a branch.
	ErrDetachedHEAD = internal.ErrDetachedHEAD
	// ErrOriginalChanged indicates that the original checkout changed after preflight.
	ErrOriginalChanged = internal.ErrOriginalChanged
	// ErrMergeConflict indicates a task merge conflict.
	ErrMergeConflict = internal.ErrMergeConflict
)

// Preflight validates the original checkout and creates a deterministic,
// write-free plan for Productize-owned task worktrees.
func Preflight(ctx context.Context, opts Options) (*Lifecycle, error) {
	return internal.Preflight(ctx, opts)
}
