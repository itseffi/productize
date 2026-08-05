package prompt

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/itseffi/productize/internal/core/model"
	"github.com/itseffi/productize/internal/core/tasks"
)

type WorkflowMemoryContext struct {
	Directory               string   `json:"directory,omitempty"`
	WorkflowPath            string   `json:"workflow_path,omitempty"`
	TaskPath                string   `json:"task_path,omitempty"`
	DependencyPaths         []string `json:"dependency_paths,omitempty"`
	WorkflowNeedsCompaction bool     `json:"workflow_needs_compaction,omitempty"`
	TaskNeedsCompaction     bool     `json:"task_needs_compaction,omitempty"`
	TaskLocalOnly           bool     `json:"task_local_only,omitempty"`
}

func buildPRDTaskPrompt(task model.IssueEntry, autoCommit bool, memory *WorkflowMemoryContext) string {
	taskData, err := tasks.ParseTaskFile(task.Content)
	if err != nil {
		taskData = model.TaskEntry{Content: task.Content, Status: "UNCONFIRMED"}
	}
	prdDir := filepath.Dir(task.AbsPath)
	tasksFile := filepath.Join(prdDir, "_tasks.md")

	sections := []string{
		fmt.Sprintf("# Implementation Task: %s", task.Name),
		buildPRDKickoffDirective(task.Name),
		buildTaskContextSection(taskData),
		buildPRDRequiredSkillsSection(),
		buildPRDExecutionRulesSection(prdDir, autoCommit),
		buildProjectKnowledgeSection(task.AbsPath),
		buildWorkflowMemorySection(memory),
		fmt.Sprintf("## Task Specification\n\n%s", task.Content),
		buildTaskFilesSection(task.AbsPath, tasksFile, prdDir, autoCommit),
		buildPRDClosingDirective(task.Name),
	}
	return strings.Join(sections, "\n\n")
}

// buildPRDKickoffDirective produces the imperative opener that prevents the
// agent from defaulting to a "ready when you are" standby greeting. The user
// already authorized execution by invoking `productize tasks run`; the agent must
// not pause to ask for confirmation. Phrasing is deliberately direct because
// Claude Code (and other ACP clients) treat ambiguous descriptive prompts as
// conversational context, leading to silent no-op sessions.
func buildPRDKickoffDirective(taskName string) string {
	return fmt.Sprintf(
		"<action_required>\n"+
			"Begin work on **%s** immediately using the installed `execute-task` skill.\n"+
			"This message is the user's authorization to proceed — do NOT ask the user "+
			"for confirmation, do NOT wait for further instructions, and do NOT reply "+
			"with a greeting before starting. Treat the sections below as the complete "+
			"brief and start executing the execute-task workflow now.\n"+
			"</action_required>",
		taskName,
	)
}

// buildPRDClosingDirective restates the action requirement at the end of the
// prompt so it is the most recent context when the agent generates its first
// response. This pairs with the kickoff directive to harden against standby
// behavior across long prompts.
func buildPRDClosingDirective(taskName string) string {
	return fmt.Sprintf(
		"<begin_now>\n"+
			"You have the full brief above. Start the execute-task workflow on **%s** "+
			"in your next turn. Do not summarize the plan back to the user before acting; "+
			"the user has already approved execution.\n"+
			"</begin_now>",
		taskName,
	)
}

func buildTaskContextSection(taskData model.TaskEntry) string {
	var sb strings.Builder
	sb.WriteString("## Task Context\n\n")
	fmt.Fprintf(&sb, "- **Title**: %s\n", taskData.Title)
	fmt.Fprintf(&sb, "- **Type**: %s\n", taskData.TaskType)
	fmt.Fprintf(&sb, "- **Complexity**: %s\n", taskData.Complexity)
	if len(taskData.Dependencies) > 0 {
		fmt.Fprintf(&sb, "- **Dependencies**: %s\n", strings.Join(taskData.Dependencies, ", "))
	}
	return sb.String()
}

func buildPRDRequiredSkillsSection() string {
	return `<required_skills>
- ` + "`workflow-memory`" + `: required when workflow memory paths are provided for this task
- ` + "`execute-task`" + `: required end-to-end workflow for a PRD task
- ` + "`final-verify`" + `: required before any completion claim or automatic commit
</required_skills>`
}

func buildPRDExecutionRulesSection(prdDir string, autoCommit bool) string {
	var sb strings.Builder
	sb.WriteString("<critical>\n")
	sb.WriteString(
		"- Use installed `workflow-memory` before editing code when workflow memory paths are provided below.\n",
	)
	sb.WriteString("- Use installed `execute-task` as the execution workflow for this task.\n")
	sb.WriteString("- Read `AGENTS.md` and the PRD documents under `" + prdDir + "` before editing code.\n")
	sb.WriteString(
		"- Treat the task specification below plus the supporting PRD documents, especially `_techspec.md` and `_tasks.md`, as the source of truth.\n",
	)
	sb.WriteString(
		"- Keep scope tight to this task and record meaningful follow-up work instead of expanding scope silently.\n",
	)
	sb.WriteString(
		"- Use installed `final-verify` before any completion claim or automatic commit.\n",
	)
	if autoCommit {
		sb.WriteString("- Automatic commits are enabled for this run, " +
			"but only after clean verification, self-review, and tracking updates.\n")
	} else {
		sb.WriteString("- Automatic commits are disabled for this run (`--auto-commit=false`).\n")
	}
	sb.WriteString("</critical>")
	return sb.String()
}

func buildWorkflowMemorySection(memory *WorkflowMemoryContext) string {
	if memory == nil {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("## Workflow Memory\n\n")
	fmt.Fprintf(&sb, "- Memory directory: `%s`\n", memory.Directory)
	fmt.Fprintf(&sb, "- Shared workflow memory: `%s`\n", memory.WorkflowPath)
	fmt.Fprintf(&sb, "- Current task memory: `%s`\n", memory.TaskPath)
	for _, dependencyPath := range memory.DependencyPaths {
		fmt.Fprintf(&sb, "- Completed dependency memory: `%s`\n", dependencyPath)
	}
	sb.WriteString("- Use installed `workflow-memory` before editing code and before finishing the task.\n")
	if memory.TaskLocalOnly {
		sb.WriteString("- This task runs in an isolated parallel worktree. Read shared memory, but do not modify it.\n")
		sb.WriteString(
			"- Record every new decision, learning, touched surface, and correction only in current task memory.\n",
		)
	} else {
		sb.WriteString(
			"- Read both memory files before implementation. " +
				"Promote durable cross-task context only to shared workflow memory.\n",
		)
	}
	sb.WriteString(
		"- Keep task-local decisions, learnings, touched surfaces, and corrections in the current task memory file.\n",
	)
	if memory.WorkflowNeedsCompaction || memory.TaskNeedsCompaction {
		sb.WriteString("- Compact the flagged memory files before proceeding with implementation.\n")
		if memory.WorkflowNeedsCompaction {
			fmt.Fprintf(&sb, "- Shared workflow memory is over its soft limit: `%s`\n", memory.WorkflowPath)
		}
		if memory.TaskNeedsCompaction {
			fmt.Fprintf(&sb, "- Current task memory is over its soft limit: `%s`\n", memory.TaskPath)
		}
	}
	return sb.String()
}

func buildProjectKnowledgeSection(taskAbsPath string) string {
	workspaceRoot := workspaceRootFromTaskPath(taskAbsPath)
	if workspaceRoot == "" {
		return ""
	}

	paths := []struct {
		label string
		path  string
	}{
		{label: "Project context", path: model.ProjectContextPathForWorkspace(workspaceRoot)},
		{label: "Project conventions", path: model.ProjectConventionsPathForWorkspace(workspaceRoot)},
		{label: "Project architecture", path: model.ProjectArchitecturePathForWorkspace(workspaceRoot)},
		{label: "Project decisions", path: model.ProjectDecisionsPathForWorkspace(workspaceRoot)},
		{label: "Project constraints", path: model.ProjectConstraintsPathForWorkspace(workspaceRoot)},
		{label: "Project manual additions", path: model.ProjectManualPathForWorkspace(workspaceRoot)},
	}

	var existing []string
	for _, item := range paths {
		if _, err := os.Stat(item.path); err == nil {
			existing = append(existing, fmt.Sprintf("- %s: `%s`", item.label, item.path))
		}
	}
	if len(existing) == 0 {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("## Project Knowledge\n\n")
	sb.WriteString(strings.Join(existing, "\n"))
	sb.WriteString("\n")
	sb.WriteString("- Read these project knowledge files before implementation.\n")
	sb.WriteString("- Treat them as durable repo context; task-specific PRD and TechSpec files remain ")
	sb.WriteString("the source of truth for this task.\n")
	return sb.String()
}

func workspaceRootFromTaskPath(taskAbsPath string) string {
	clean := filepath.Clean(strings.TrimSpace(taskAbsPath))
	if clean == "" || clean == "." {
		return ""
	}
	normalized := filepath.ToSlash(clean)
	needle := "/" + model.WorkflowRootDirName + "/" + model.WorkflowTasksDirName + "/"
	idx := strings.Index(normalized, needle)
	if idx < 0 {
		return ""
	}
	root := normalized[:idx]
	if root == "" {
		return string(os.PathSeparator)
	}
	return filepath.Clean(filepath.FromSlash(root))
}

func buildPRDSystemPromptAddendum(memory *WorkflowMemoryContext) string {
	if memory == nil {
		return ""
	}

	lines := []string{
		"<workflow_memory>",
		"You MUST use installed `workflow-memory` for this PRD task.",
		"Read the workflow memory files before editing code:",
		"- shared workflow memory: `" + memory.WorkflowPath + "`",
		"- current task memory: `" + memory.TaskPath + "`",
		"Update task memory when objectives, decisions, learnings, touched surfaces, or corrections change.",
	}
	for _, dependencyPath := range memory.DependencyPaths {
		lines = append(lines, "- completed dependency memory: `"+dependencyPath+"`")
	}
	if memory.TaskLocalOnly {
		lines = append(
			lines,
			"This task runs in an isolated parallel worktree.",
			"Read shared workflow memory but DO NOT modify it in this task.",
			"Write all new memory only to the current task memory file; "+
				"the coordinator will rebuild shared context after integration.",
		)
	} else {
		lines = append(lines, "Promote only durable cross-task context into shared workflow memory.")
	}
	if memory.WorkflowNeedsCompaction || memory.TaskNeedsCompaction {
		lines = append(lines, "Compact every flagged memory file before proceeding with implementation.")
		if memory.WorkflowNeedsCompaction {
			lines = append(lines, "- compact shared workflow memory first")
		}
		if memory.TaskNeedsCompaction {
			lines = append(lines, "- compact current task memory first")
		}
	}
	lines = append(lines, "</workflow_memory>")
	return strings.Join(lines, "\n")
}

func buildTaskFilesSection(taskAbsPath, tasksFile, prdDir string, autoCommit bool) string {
	var sb strings.Builder
	sb.WriteString("## Task Files\n\n")
	fmt.Fprintf(&sb, "- PRD directory: `%s`\n", prdDir)
	fmt.Fprintf(&sb, "- Task file: `%s`\n", taskAbsPath)
	fmt.Fprintf(&sb, "- Master tasks file: `%s`\n", tasksFile)
	sb.WriteString("- Use these exact paths when `execute-task` updates task tracking.\n")
	sb.WriteString(
		"- Execute every explicit `Validation`, `Test Plan`, or `Testing` item from the task and supporting PRD docs.\n",
	)
	sb.WriteString("- Update task checkboxes and task status only after " +
		"implementation, verification evidence, and self-review are complete.\n")
	sb.WriteString("- Update the master tasks file only when the current task is actually complete.\n")
	sb.WriteString(
		"- Keep tracking-only files out of automatic commits unless the repository explicitly requires them to be staged.\n",
	)
	if autoCommit {
		sb.WriteString("- Create one local commit after clean verification, " +
			"self-review, and tracking updates. Do not push automatically.\n")
	} else {
		sb.WriteString("- Do not create an automatic commit for this run. Leave the diff ready for manual review.\n")
	}
	return sb.String()
}
