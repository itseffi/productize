package taskworktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type gitRunner interface {
	output(context.Context, string, ...string) (string, error)
	branchExists(context.Context, string, string) (bool, error)
	refExists(context.Context, string, string) (bool, error)
	isAncestor(context.Context, string, string, string) (bool, error)
	worktrees(context.Context, string) (map[string]string, error)
}

type commandGitRunner struct{}

type gitError struct {
	args     []string
	exitCode int
	stderr   string
	err      error
}

func (e *gitError) Error() string {
	if e == nil {
		return "git command failed"
	}
	detail := strings.TrimSpace(e.stderr)
	if detail == "" {
		return fmt.Sprintf("git %s: %v", strings.Join(e.args, " "), e.err)
	}
	return fmt.Sprintf("git %s: %v (%s)", strings.Join(e.args, " "), e.err, detail)
}

func (e *gitError) Unwrap() error { return e.err }

func (commandGitRunner) output(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(sanitizedGitEnv(), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.String(), nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		err = errors.Join(ctxErr, err)
	}
	exitCode := -1
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		exitCode = exitErr.ExitCode()
	}
	return "", &gitError{
		args:     append([]string(nil), args...),
		exitCode: exitCode,
		stderr:   stderr.String(),
		err:      err,
	}
}

func (r commandGitRunner) branchExists(ctx context.Context, dir, branch string) (bool, error) {
	return r.refExists(ctx, dir, "refs/heads/"+branch)
}

func (r commandGitRunner) refExists(ctx context.Context, dir, ref string) (bool, error) {
	_, err := r.output(ctx, dir, "rev-parse", "--verify", "--quiet", ref)
	if err == nil {
		return true, nil
	}
	if isExitCode(err, 1) {
		return false, nil
	}
	return false, err
}

func (r commandGitRunner) isAncestor(ctx context.Context, dir, ancestor, descendant string) (bool, error) {
	_, err := r.output(ctx, dir, "merge-base", "--is-ancestor", ancestor, descendant)
	if err == nil {
		return true, nil
	}
	if isExitCode(err, 1) {
		return false, nil
	}
	return false, err
}

func (r commandGitRunner) worktrees(ctx context.Context, dir string) (map[string]string, error) {
	output, err := r.output(ctx, dir, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, fmt.Errorf("task worktree: list Git worktrees: %w", err)
	}
	result := make(map[string]string)
	var path string
	for _, line := range strings.Split(output, "\x00") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			path = strings.TrimPrefix(line, "worktree ")
			canonical, canonicalErr := canonicalRegisteredPath(path)
			if canonicalErr != nil {
				return nil, canonicalErr
			}
			path = canonical
		case strings.HasPrefix(line, "branch ") && path != "":
			branch := strings.TrimPrefix(line, "branch refs/heads/")
			result[path] = branch
		case line == "":
			path = ""
		}
	}
	return result, nil
}

func canonicalRegisteredPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("task worktree: resolve registered worktree %q: %w", path, err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err == nil {
		return filepath.Clean(resolved), nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return filepath.Clean(abs), nil
	}
	return "", fmt.Errorf("task worktree: resolve registered worktree %q: %w", path, err)
}

func isExitCode(err error, code int) bool {
	var commandErr *gitError
	return errors.As(err, &commandErr) && commandErr.exitCode == code
}

func sanitizedGitEnv() []string {
	env := os.Environ()
	filtered := make([]string, 0, len(env))
	for _, kv := range env {
		key := kv
		if separator := strings.IndexByte(kv, '='); separator >= 0 {
			key = kv[:separator]
		}
		switch key {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_NAMESPACE":
			continue
		}
		filtered = append(filtered, kv)
	}
	return filtered
}
