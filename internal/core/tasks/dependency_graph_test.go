package tasks

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestBuildDependencyGraphNormalizesNodesDeterministically(t *testing.T) {
	t.Parallel()

	graph, err := BuildDependencyGraph([]DependencyNode{
		{ID: "task_10.md", Status: " pending ", Dependencies: []string{" task_02.md ", "task_02"}},
		{ID: "task_02", Status: "completed"},
		{ID: "task_01", Status: "pending"},
	})
	if err != nil {
		t.Fatalf("build dependency graph: %v", err)
	}

	want := []DependencyNode{
		{ID: "task_01", Status: "pending"},
		{ID: "task_02", Status: "completed"},
		{ID: "task_10", Status: "pending", Dependencies: []string{"task_02"}},
	}
	if got := graph.Nodes(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Nodes() mismatch\nwant: %#v\ngot:  %#v", want, got)
	}

	got := graph.Nodes()
	got[2].Dependencies[0] = "mutated"
	if secondRead := graph.Nodes(); !reflect.DeepEqual(secondRead, want) {
		t.Fatalf("Nodes() exposed mutable graph state: %#v", secondRead)
	}
}

func TestBuildDependencyGraphReportsStableValidationIssues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		nodes      []DependencyNode
		wantIssues []DependencyIssue
		wantText   []string
	}{
		{
			name:       "empty task ID",
			nodes:      []DependencyNode{{ID: " ", Status: "pending"}},
			wantIssues: []DependencyIssue{{Code: DependencyIssueInvalidTaskID}},
			wantText:   []string{"task ID cannot be empty"},
		},
		{
			name: "duplicate IDs after normalization",
			nodes: []DependencyNode{
				{ID: "task_01", Status: "pending"},
				{ID: "task_01.md", Status: "completed"},
			},
			wantIssues: []DependencyIssue{{
				Code:   DependencyIssueDuplicateTaskID,
				TaskID: "task_01",
			}},
			wantText: []string{`duplicate task ID "task_01"`, "task IDs must be unique"},
		},
		{
			name: "missing and self dependencies",
			nodes: []DependencyNode{
				{ID: "task_02", Status: "pending", Dependencies: []string{"task_99", "task_02"}},
				{ID: "task_01", Status: "pending"},
			},
			wantIssues: []DependencyIssue{
				{
					Code:       DependencyIssueMissingDependency,
					TaskID:     "task_02",
					Dependency: "task_99",
				},
				{
					Code:       DependencyIssueSelfDependency,
					TaskID:     "task_02",
					Dependency: "task_02",
				},
			},
			wantText: []string{
				`task "task_02" references missing dependency "task_99"`,
				`task "task_02" depends on itself`,
			},
		},
		{
			name: "multiple cycles",
			nodes: []DependencyNode{
				{ID: "task_04", Status: "pending", Dependencies: []string{"task_03"}},
				{ID: "task_02", Status: "pending", Dependencies: []string{"task_01"}},
				{ID: "task_03", Status: "pending", Dependencies: []string{"task_04"}},
				{ID: "task_01", Status: "pending", Dependencies: []string{"task_02"}},
			},
			wantIssues: []DependencyIssue{
				{
					Code:   DependencyIssueCycle,
					TaskID: "task_01",
					Cycle:  []string{"task_01", "task_02"},
				},
				{
					Code:   DependencyIssueCycle,
					TaskID: "task_03",
					Cycle:  []string{"task_03", "task_04"},
				},
			},
			wantText: []string{
				"dependency cycle among tasks task_01, task_02",
				"dependency cycle among tasks task_03, task_04",
			},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			graph, err := BuildDependencyGraph(tt.nodes)
			if err == nil {
				t.Fatal("expected dependency graph validation error")
			}
			if graph != nil {
				t.Fatalf("graph = %#v, want nil after validation failure", graph)
			}

			var graphErr *DependencyGraphError
			if !errors.As(err, &graphErr) {
				t.Fatalf("error type = %T, want *DependencyGraphError: %v", err, err)
			}
			if !reflect.DeepEqual(graphErr.Issues, tt.wantIssues) {
				t.Fatalf("issues mismatch\nwant: %#v\ngot:  %#v", tt.wantIssues, graphErr.Issues)
			}
			for _, part := range tt.wantText {
				if !strings.Contains(err.Error(), part) {
					t.Fatalf("error %q does not contain %q", err, part)
				}
			}
		})
	}
}

func TestDependencyGraphWaves(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		nodes []DependencyNode
		limit int
		want  [][]string
	}{
		{
			name: "orders independent and dependent tasks",
			nodes: []DependencyNode{
				{ID: "task_04", Status: "pending", Dependencies: []string{"task_02", "task_03"}},
				{ID: "task_03", Status: "pending", Dependencies: []string{"task_01"}},
				{ID: "task_02", Status: "pending", Dependencies: []string{"task_01"}},
				{ID: "task_01", Status: "pending"},
			},
			limit: 4,
			want:  [][]string{{"task_01"}, {"task_02", "task_03"}, {"task_04"}},
		},
		{
			name: "completed dependencies are already satisfied",
			nodes: []DependencyNode{
				{ID: "task_03", Status: "pending", Dependencies: []string{"task_02"}},
				{ID: "task_02", Status: "pending", Dependencies: []string{"task_01"}},
				{ID: "task_01", Status: "completed"},
			},
			limit: 3,
			want:  [][]string{{"task_02"}, {"task_03"}},
		},
		{
			name: "cap is applied and readiness is reevaluated after each wave",
			nodes: []DependencyNode{
				{ID: "task_05", Status: "pending"},
				{ID: "task_04", Status: "pending"},
				{ID: "task_03", Status: "pending", Dependencies: []string{"task_02"}},
				{ID: "task_02", Status: "pending", Dependencies: []string{"task_01"}},
				{ID: "task_01", Status: "pending"},
			},
			limit: 2,
			want:  [][]string{{"task_01", "task_04"}, {"task_02", "task_05"}, {"task_03"}},
		},
		{
			name: "cap one preserves deterministic ready order",
			nodes: []DependencyNode{
				{ID: "task_04", Status: "pending"},
				{ID: "task_02", Status: "pending", Dependencies: []string{"task_01"}},
				{ID: "task_01", Status: "pending"},
			},
			limit: 1,
			want:  [][]string{{"task_01"}, {"task_02"}, {"task_04"}},
		},
		{
			name: "all tasks completed",
			nodes: []DependencyNode{
				{ID: "task_01", Status: "completed"},
				{ID: "task_02", Status: "completed", Dependencies: []string{"task_01"}},
			},
			limit: 2,
			want:  [][]string{},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			graph, err := BuildDependencyGraph(tt.nodes)
			if err != nil {
				t.Fatalf("build dependency graph: %v", err)
			}
			waves, err := graph.Waves(tt.limit)
			if err != nil {
				t.Fatalf("plan waves: %v", err)
			}
			if got := waveIDs(waves); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("wave IDs mismatch\nwant: %#v\ngot:  %#v", tt.want, got)
			}
		})
	}
}

func TestDependencyGraphWavesRejectsInvalidLimit(t *testing.T) {
	t.Parallel()

	graph, err := BuildDependencyGraph([]DependencyNode{{ID: "task_01", Status: "pending"}})
	if err != nil {
		t.Fatalf("build dependency graph: %v", err)
	}
	if _, err := graph.Waves(0); err == nil || !strings.Contains(err.Error(), "greater than zero") {
		t.Fatalf("Waves(0) error = %v, want actionable concurrency error", err)
	}
}

func TestDependencyGraphWavesCanIncludeCompletedTasks(t *testing.T) {
	t.Parallel()

	graph, err := BuildDependencyGraph([]DependencyNode{
		{ID: "task_02", Status: "completed", Dependencies: []string{"task_01"}},
		{ID: "task_01", Status: "completed"},
	})
	if err != nil {
		t.Fatalf("build dependency graph: %v", err)
	}
	waves, err := graph.WavesWithOptions(2, true)
	if err != nil {
		t.Fatalf("plan waves including completed tasks: %v", err)
	}
	if got, want := waveIDs(waves), [][]string{{"task_01"}, {"task_02"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("wave IDs mismatch\nwant: %#v\ngot:  %#v", want, got)
	}
}

func TestReadDependencyGraphUsesTaskParserMetadata(t *testing.T) {
	t.Parallel()

	tasksDir := t.TempDir()
	writeDependencyTask(t, tasksDir, "task_02.md", "pending", []string{"task_01.md"})
	writeDependencyTask(t, tasksDir, "task_01.md", "completed", nil)

	graph, err := ReadDependencyGraph(tasksDir)
	if err != nil {
		t.Fatalf("read dependency graph: %v", err)
	}
	waves, err := graph.Waves(2)
	if err != nil {
		t.Fatalf("plan waves: %v", err)
	}
	if got, want := waveIDs(waves), [][]string{{"task_02"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("wave IDs mismatch\nwant: %#v\ngot:  %#v", want, got)
	}
}

func waveIDs(waves [][]DependencyNode) [][]string {
	ids := make([][]string, 0, len(waves))
	for _, wave := range waves {
		waveIDs := make([]string, 0, len(wave))
		for _, node := range wave {
			waveIDs = append(waveIDs, node.ID)
		}
		ids = append(ids, waveIDs)
	}
	return ids
}

func writeDependencyTask(
	t *testing.T,
	tasksDir string,
	name string,
	status string,
	dependencies []string,
) {
	t.Helper()

	dependencyLines := "dependencies: []"
	if len(dependencies) > 0 {
		lines := make([]string, 0, len(dependencies)+1)
		lines = append(lines, "dependencies:")
		for _, dependency := range dependencies {
			lines = append(lines, "  - "+dependency)
		}
		dependencyLines = strings.Join(lines, "\n")
	}
	content := strings.Join([]string{
		"---",
		"status: " + status,
		"title: Dependency fixture",
		"type: backend",
		"complexity: medium",
		dependencyLines,
		"---",
		"",
		"# Dependency fixture",
		"",
	}, "\n")
	if err := os.WriteFile(filepath.Join(tasksDir, name), []byte(content), 0o600); err != nil {
		t.Fatalf("write dependency task %s: %v", name, err)
	}
}
