# Parallel Task Worktrees

## Goal

Allow `productize tasks run <slug> --concurrent N` to execute dependency-ready
PRD tasks concurrently without allowing multiple coding agents to mutate the
same checkout.

Sequential execution remains the default and preserves its current behavior.

## Architecture

Productize will treat task frontmatter dependencies as a directed acyclic
graph. Before a run starts, it validates missing references, self-dependencies,
and cycles. The scheduler selects a deterministic wave of pending tasks whose
dependencies have completed and caps active tasks at the requested concurrency.

For concurrent runs, the daemon creates a run integration branch and a
Productize-owned integration worktree. Each ready task receives its own branch
and worktree rooted at the current integration commit. Worktrees live under the
Productize home instead of inside the user's repository.

Each task executes through the existing preparation, agent, journal, and result
pipeline. Successful task changes are committed on the task branch. Productize
then merges successful branches into the integration branch in task-number
order. A new wave begins only after the preceding wave is integrated and
verified.

## Git Safety

Parallel mode requires a Git repository and a clean starting worktree. It never
stashes, resets, discards, or overwrites user changes.

Productize records the starting branch and commit. After final verification it
fast-forwards the starting checkout only when it is still clean, remains on the
same branch, and still points at the starting commit. Otherwise, it leaves the
verified integration branch intact and reports the exact merge command.

Merge conflicts are aborted in the Productize-owned integration worktree. The
task branch and diagnostic worktree are retained for inspection. No automatic
conflict resolution or force update is attempted.

## Workflow Memory

Parallel workers read the shared memory snapshot present at the beginning of a
wave but write only their per-task memory files. After task branches merge, the
coordinator rebuilds the shared memory deterministically from the integrated
per-task records before scheduling dependent tasks. This removes shared-file
write races while preserving durable workflow context.

## CLI and Configuration

`productize tasks run` gains `--concurrent`. Values greater than one enable the
worktree scheduler; one retains ordered execution. Task batch size remains one.

`[tasks.run].concurrent` provides the workspace default. `--detach` remains a
presentation choice and does not change isolation semantics.

Dry-run output includes the validated dependency graph, execution waves,
concurrency, branch names, worktree locations, merge order, and finalization
strategy, without creating Git refs, directories, runs, or daemon mutations.

## Run State and Recovery

The existing run journal and daemon read models will record scheduler state,
including task attempts, dependencies, waves, branches, worktrees, commits,
merge outcomes, verification outcomes, blocked tasks, and next actions.

Cancellation stops and drains owned agent processes and prevents new tasks from
starting. Worktrees containing failed or uncommitted changes are retained;
clean completed worktrees may be removed. Verified successful tasks are safely
finalized even when a sibling fails, so a normal rerun uses their completed task
metadata and does not duplicate completed work. Interrupted daemon processes
retain their checkpoint, branches, and worktrees for manual recovery.

Independent tasks may finish after another task fails, but dependents of a
failed or unmerged task remain blocked. The run reports partial progress rather
than pretending the workflow completed.

## Verification

Each isolated task continues to use the existing task verification contract.
The coordinator verifies every integrated wave and performs final verification
before advancing the starting branch.

Tests cover graph validation, deterministic waves, bounded concurrency, task
failure, merge conflict, cancellation, retained-resource recovery, dirty repositories,
changed starting branches, worktree cleanup and retention, dry-run purity,
workflow-memory folding, daemon transport, and race safety. Repository
acceptance requires `make verify`.

## Implementation Plan

1. Add graph parsing, validation, deterministic wave selection, and scheduler
   state types around the existing task metadata.
2. Add a focused Git worktree lifecycle package with injectable command
   execution and real-repository integration tests.
3. Extend task-run CLI/config/transport contracts with concurrency and stable
   scheduler reporting.
4. Integrate parallel scheduling with the existing planner, executor, daemon,
   journal, cancellation, and result paths without creating a second agent
   execution stack.
5. Make parallel workflow memory task-local during a wave and rebuild shared
   memory deterministically after integration.
6. Add safe merge, verification, final fast-forward, recovery, and cleanup
   behavior.
7. Update runtime guidance and user documentation, then run the full
   verification gate.
