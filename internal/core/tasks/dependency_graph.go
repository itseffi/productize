package tasks

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/itseffi/productize/internal/core/model"
)

// DependencyIssueCode identifies a stable task dependency validation failure.
type DependencyIssueCode string

const (
	DependencyIssueInvalidTaskID     DependencyIssueCode = "invalid_task_id"
	DependencyIssueDuplicateTaskID   DependencyIssueCode = "duplicate_task_id"
	DependencyIssueMissingDependency DependencyIssueCode = "missing_dependency"
	DependencyIssueSelfDependency    DependencyIssueCode = "self_dependency"
	DependencyIssueCycle             DependencyIssueCode = "dependency_cycle"
)

// DependencyNode is the scheduler-facing representation of one workflow task.
type DependencyNode struct {
	ID           string   `json:"id"`
	Status       string   `json:"status"`
	Dependencies []string `json:"dependencies,omitempty"`
}

// DependencyIssue describes one actionable dependency graph problem.
type DependencyIssue struct {
	Code       DependencyIssueCode `json:"code"`
	TaskID     string              `json:"task_id,omitempty"`
	Dependency string              `json:"dependency,omitempty"`
	Cycle      []string            `json:"cycle,omitempty"`
}

// DependencyGraphError reports all dependency graph problems in stable order.
type DependencyGraphError struct {
	Issues []DependencyIssue `json:"issues"`
}

func (e *DependencyGraphError) Error() string {
	if e == nil || len(e.Issues) == 0 {
		return "task dependency graph is invalid"
	}

	messages := make([]string, 0, len(e.Issues))
	for _, issue := range e.Issues {
		messages = append(messages, formatDependencyIssue(issue))
	}
	return "task dependency graph is invalid: " + strings.Join(messages, "; ")
}

// DependencyGraph stores an immutable, validated workflow dependency graph.
type DependencyGraph struct {
	nodes map[string]DependencyNode
	order []string
}

// BuildDependencyGraph normalizes and validates workflow dependency nodes.
func BuildDependencyGraph(input []DependencyNode) (*DependencyGraph, error) {
	nodes, order, issues := normalizeDependencyNodes(input)
	issues = append(issues, validateDependencyReferences(nodes, order)...)
	issues = append(issues, findDependencyCycles(nodes, order)...)
	sortDependencyIssues(issues)
	if len(issues) > 0 {
		return nil, &DependencyGraphError{Issues: issues}
	}

	return &DependencyGraph{nodes: nodes, order: order}, nil
}

// ReadDependencyGraph parses all workflow task files and builds their dependency graph.
func ReadDependencyGraph(tasksDir string) (*DependencyGraph, error) {
	nodes := make([]DependencyNode, 0)
	if err := walkTaskFiles(tasksDir, func(entry model.IssueEntry, task model.TaskEntry) error {
		nodes = append(nodes, DependencyNode{
			ID:           entry.CodeFile,
			Status:       task.Status,
			Dependencies: task.Dependencies,
		})
		return nil
	}); err != nil {
		return nil, fmt.Errorf("read task dependency graph: %w", err)
	}

	graph, err := BuildDependencyGraph(nodes)
	if err != nil {
		return nil, fmt.Errorf("build task dependency graph: %w", err)
	}
	return graph, nil
}

// Nodes returns every graph node in deterministic task order.
func (g *DependencyGraph) Nodes() []DependencyNode {
	if g == nil {
		return nil
	}

	nodes := make([]DependencyNode, 0, len(g.order))
	for _, id := range g.order {
		nodes = append(nodes, cloneDependencyNode(g.nodes[id]))
	}
	return nodes
}

// Waves returns dependency-ready, deterministically ordered waves of unfinished tasks.
// Dependencies are re-evaluated after every wave, and each wave contains at most limit tasks.
func (g *DependencyGraph) Waves(limit int) ([][]DependencyNode, error) {
	return g.WavesWithOptions(limit, false)
}

// WavesWithOptions returns deterministic waves and optionally schedules tasks
// whose status is already completed.
func (g *DependencyGraph) WavesWithOptions(
	limit int,
	includeCompleted bool,
) ([][]DependencyNode, error) {
	if g == nil {
		return nil, errors.New("task dependency graph is required")
	}
	if limit < 1 {
		return nil, fmt.Errorf("task concurrency must be greater than zero, got %d", limit)
	}

	satisfied := make(map[string]struct{}, len(g.nodes))
	remaining := make(map[string]struct{}, len(g.nodes))
	for _, id := range g.order {
		if !includeCompleted && IsTaskCompleted(model.TaskEntry{Status: g.nodes[id].Status}) {
			satisfied[id] = struct{}{}
			continue
		}
		remaining[id] = struct{}{}
	}

	waves := make([][]DependencyNode, 0)
	for len(remaining) > 0 {
		ready := g.readyNodes(remaining, satisfied)
		if len(ready) == 0 {
			return nil, errors.New("task dependency graph has unfinished tasks with no satisfiable dependency path")
		}
		if len(ready) > limit {
			ready = ready[:limit]
		}

		wave := make([]DependencyNode, 0, len(ready))
		for _, id := range ready {
			wave = append(wave, cloneDependencyNode(g.nodes[id]))
			delete(remaining, id)
			satisfied[id] = struct{}{}
		}
		waves = append(waves, wave)
	}
	return waves, nil
}

func (g *DependencyGraph) readyNodes(
	remaining map[string]struct{},
	satisfied map[string]struct{},
) []string {
	ready := make([]string, 0, len(remaining))
	for _, id := range g.order {
		if _, ok := remaining[id]; !ok {
			continue
		}
		if dependenciesSatisfied(g.nodes[id].Dependencies, satisfied) {
			ready = append(ready, id)
		}
	}
	return ready
}

func dependenciesSatisfied(dependencies []string, satisfied map[string]struct{}) bool {
	for _, dependency := range dependencies {
		if _, ok := satisfied[dependency]; !ok {
			return false
		}
	}
	return true
}

func normalizeDependencyNodes(
	input []DependencyNode,
) (map[string]DependencyNode, []string, []DependencyIssue) {
	nodes := make(map[string]DependencyNode, len(input))
	counts := make(map[string]int, len(input))
	issues := make([]DependencyIssue, 0)
	for _, inputNode := range input {
		id := normalizeDependencyID(inputNode.ID)
		if id == "" {
			issues = append(issues, DependencyIssue{Code: DependencyIssueInvalidTaskID})
			continue
		}

		counts[id]++
		if counts[id] > 1 {
			continue
		}
		nodes[id] = DependencyNode{
			ID:           id,
			Status:       strings.TrimSpace(inputNode.Status),
			Dependencies: normalizeGraphDependencies(inputNode.Dependencies),
		}
	}

	order := make([]string, 0, len(nodes))
	for id := range nodes {
		order = append(order, id)
		if counts[id] > 1 {
			issues = append(issues, DependencyIssue{
				Code:   DependencyIssueDuplicateTaskID,
				TaskID: id,
			})
		}
	}
	slices.SortFunc(order, compareDependencyIDs)
	return nodes, order, issues
}

func validateDependencyReferences(
	nodes map[string]DependencyNode,
	order []string,
) []DependencyIssue {
	issues := make([]DependencyIssue, 0)
	for _, id := range order {
		for _, dependency := range nodes[id].Dependencies {
			switch {
			case dependency == id:
				issues = append(issues, DependencyIssue{
					Code:       DependencyIssueSelfDependency,
					TaskID:     id,
					Dependency: dependency,
				})
			case !dependencyNodeExists(nodes, dependency):
				issues = append(issues, DependencyIssue{
					Code:       DependencyIssueMissingDependency,
					TaskID:     id,
					Dependency: dependency,
				})
			}
		}
	}
	return issues
}

func dependencyNodeExists(nodes map[string]DependencyNode, id string) bool {
	_, ok := nodes[id]
	return ok
}

func findDependencyCycles(
	nodes map[string]DependencyNode,
	order []string,
) []DependencyIssue {
	state := dependencySCCState{
		nodes:   nodes,
		indices: make(map[string]int, len(nodes)),
		lowLink: make(map[string]int, len(nodes)),
		onStack: make(map[string]bool, len(nodes)),
		index:   1,
	}
	for _, id := range order {
		if state.indices[id] == 0 {
			state.visit(id)
		}
	}

	issues := make([]DependencyIssue, 0, len(state.cycles))
	for _, cycle := range state.cycles {
		issues = append(issues, DependencyIssue{
			Code:   DependencyIssueCycle,
			TaskID: cycle[0],
			Cycle:  cycle,
		})
	}
	return issues
}

type dependencySCCState struct {
	nodes   map[string]DependencyNode
	indices map[string]int
	lowLink map[string]int
	onStack map[string]bool
	stack   []string
	cycles  [][]string
	index   int
}

func (s *dependencySCCState) visit(id string) {
	s.indices[id] = s.index
	s.lowLink[id] = s.index
	s.index++
	s.stack = append(s.stack, id)
	s.onStack[id] = true

	for _, dependency := range s.nodes[id].Dependencies {
		if dependency == id || !dependencyNodeExists(s.nodes, dependency) {
			continue
		}
		switch {
		case s.indices[dependency] == 0:
			s.visit(dependency)
			s.lowLink[id] = min(s.lowLink[id], s.lowLink[dependency])
		case s.onStack[dependency]:
			s.lowLink[id] = min(s.lowLink[id], s.indices[dependency])
		}
	}

	if s.lowLink[id] != s.indices[id] {
		return
	}

	component := make([]string, 0)
	for len(s.stack) > 0 {
		last := len(s.stack) - 1
		member := s.stack[last]
		s.stack = s.stack[:last]
		s.onStack[member] = false
		component = append(component, member)
		if member == id {
			break
		}
	}
	if len(component) < 2 {
		return
	}
	slices.SortFunc(component, compareDependencyIDs)
	s.cycles = append(s.cycles, component)
}

func normalizeGraphDependencies(dependencies []string) []string {
	normalized := make([]string, 0, len(dependencies))
	seen := make(map[string]struct{}, len(dependencies))
	for _, raw := range dependencies {
		dependency := normalizeDependencyID(raw)
		if dependency == "" || strings.EqualFold(dependency, "none") {
			continue
		}
		if _, ok := seen[dependency]; ok {
			continue
		}
		seen[dependency] = struct{}{}
		normalized = append(normalized, dependency)
	}
	if len(normalized) == 0 {
		return nil
	}
	slices.SortFunc(normalized, compareDependencyIDs)
	return normalized
}

func normalizeDependencyID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	return strings.TrimSuffix(trimmed, filepath.Ext(trimmed))
}

func compareDependencyIDs(a, b string) int {
	numberA := ExtractTaskNumber(a + ".md")
	numberB := ExtractTaskNumber(b + ".md")
	if numberA > 0 && numberB > 0 && numberA != numberB {
		return numberA - numberB
	}
	return strings.Compare(a, b)
}

func sortDependencyIssues(issues []DependencyIssue) {
	slices.SortStableFunc(issues, func(a, b DependencyIssue) int {
		if byTask := compareDependencyIDs(a.TaskID, b.TaskID); byTask != 0 {
			return byTask
		}
		if byCode := dependencyIssueRank(a.Code) - dependencyIssueRank(b.Code); byCode != 0 {
			return byCode
		}
		return compareDependencyIDs(a.Dependency, b.Dependency)
	})
}

func dependencyIssueRank(code DependencyIssueCode) int {
	switch code {
	case DependencyIssueInvalidTaskID:
		return 0
	case DependencyIssueDuplicateTaskID:
		return 1
	case DependencyIssueMissingDependency:
		return 2
	case DependencyIssueSelfDependency:
		return 3
	case DependencyIssueCycle:
		return 4
	default:
		return 5
	}
}

func formatDependencyIssue(issue DependencyIssue) string {
	switch issue.Code {
	case DependencyIssueInvalidTaskID:
		return "task ID cannot be empty"
	case DependencyIssueDuplicateTaskID:
		return fmt.Sprintf("duplicate task ID %q (task IDs must be unique)", issue.TaskID)
	case DependencyIssueMissingDependency:
		return fmt.Sprintf(
			"task %q references missing dependency %q (add the task or remove the dependency)",
			issue.TaskID,
			issue.Dependency,
		)
	case DependencyIssueSelfDependency:
		return fmt.Sprintf("task %q depends on itself (remove the self-dependency)", issue.TaskID)
	case DependencyIssueCycle:
		return fmt.Sprintf(
			"dependency cycle among tasks %s (remove at least one dependency edge)",
			strings.Join(issue.Cycle, ", "),
		)
	default:
		return fmt.Sprintf("task %q has an invalid dependency", issue.TaskID)
	}
}

func cloneDependencyNode(node DependencyNode) DependencyNode {
	node.Dependencies = slices.Clone(node.Dependencies)
	return node
}
