package workspace

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoadConfigFileAcceptsAndValidatesProjectKnowledge(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{
			name: "valid",
			content: `[project_knowledge]
exclude = ["fixtures/**", "generated"]
max_entries = 1000
max_source_bytes = 65536
max_section_bytes = 4096
max_document_bytes = 32768
`,
		},
		{
			name: "empty exclusion",
			content: `[project_knowledge]
exclude = [""]
`,
			wantErr: "project_knowledge.exclude[0] cannot be empty",
		},
		{
			name: "non-positive limit",
			content: `[project_knowledge]
max_entries = 0
`,
			wantErr: "project_knowledge.max_entries must be greater than zero",
		},
		{
			name: "document limit preserves ownership metadata",
			content: `[project_knowledge]
max_document_bytes = 128
`,
			wantErr: "project_knowledge.max_document_bytes must be at least 256 bytes",
		},
	}

	for _, tt := range tests {
		testCase := tt
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			configPath := filepath.Join(root, "config.toml")
			if err := os.WriteFile(configPath, []byte(testCase.content), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			cfg, _, err := loadConfigFile(context.Background(), configPath, workspaceConfigScope, root)
			if testCase.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), testCase.wantErr) {
					t.Fatalf("loadConfigFile error = %v, want containing %q", err, testCase.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("loadConfigFile: %v", err)
			}
			if cfg.ProjectKnowledge.Exclude == nil ||
				!reflect.DeepEqual(*cfg.ProjectKnowledge.Exclude, []string{"fixtures/**", "generated"}) {
				t.Fatalf("Exclude = %#v", cfg.ProjectKnowledge.Exclude)
			}
			if cfg.ProjectKnowledge.MaxDocumentBytes == nil || *cfg.ProjectKnowledge.MaxDocumentBytes != 32768 {
				t.Fatalf("MaxDocumentBytes = %#v", cfg.ProjectKnowledge.MaxDocumentBytes)
			}
		})
	}
}

func TestMergeProjectKnowledgeConfigUsesWorkspaceOverrides(t *testing.T) {
	t.Parallel()

	globalExcludes := []string{"global/**"}
	workspaceExcludes := []string{"workspace/**"}
	globalMax := 100
	workspaceMax := 200
	merged := mergeProjectKnowledgeConfig(
		ProjectKnowledgeConfig{Exclude: &globalExcludes, MaxEntries: &globalMax},
		ProjectKnowledgeConfig{Exclude: &workspaceExcludes, MaxEntries: &workspaceMax},
	)
	if merged.Exclude == nil || !reflect.DeepEqual(*merged.Exclude, workspaceExcludes) {
		t.Fatalf("Exclude = %#v, want workspace override", merged.Exclude)
	}
	if merged.MaxEntries == nil || *merged.MaxEntries != workspaceMax {
		t.Fatalf("MaxEntries = %#v, want %d", merged.MaxEntries, workspaceMax)
	}
}
