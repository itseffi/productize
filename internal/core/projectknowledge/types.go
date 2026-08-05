// Package projectknowledge builds a deterministic, portable inventory of an
// existing repository. It deliberately derives facts only from files in the
// repository and never invokes a model.
package projectknowledge

const (
	// DefaultMaxEntries bounds repository traversal.
	DefaultMaxEntries = 250_000
	// DefaultMaxSourceBytes bounds each parsed source file.
	DefaultMaxSourceBytes = 1 << 20
	// DefaultMaxSectionBytes bounds each imported Markdown section.
	DefaultMaxSectionBytes = 8 << 10
	// DefaultMaxDocumentBytes bounds each generated knowledge document.
	DefaultMaxDocumentBytes = 256 << 10
)

// Severity classifies a diagnostic.
type Severity string

const (
	SeverityInfo    Severity = "info"
	SeverityWarning Severity = "warning"
	SeverityError   Severity = "error"
)

// Diagnostic describes a deterministic inventory or import finding.
type Diagnostic struct {
	Code        string   `json:"code"`
	Severity    Severity `json:"severity"`
	Path        string   `json:"path,omitempty"`
	Message     string   `json:"message"`
	Remediation string   `json:"remediation,omitempty"`
}

// Limits controls deterministic scanner resource bounds. Zero values select
// the package defaults.
type Limits struct {
	MaxEntries       int
	MaxSourceBytes   int64
	MaxSectionBytes  int
	MaxDocumentBytes int
}

// Config controls a repository inventory.
type Config struct {
	Root     string
	Excludes []string
	Limits   Limits
}

// Command is a repository command qualified by its working directory.
type Command struct {
	WorkingDirectory string `json:"working_directory"`
	Kind             string `json:"kind"`
	Command          string `json:"command"`
}

// Unit is a detected package, service, or workspace.
type Unit struct {
	Path       string    `json:"path"`
	Name       string    `json:"name,omitempty"`
	Ecosystem  string    `json:"ecosystem"`
	Frameworks []string  `json:"frameworks,omitempty"`
	Manifests  []string  `json:"manifests"`
	Commands   []Command `json:"commands,omitempty"`
}

// Excerpt is an explicitly headed project-document section.
type Excerpt struct {
	Path     string `json:"path"`
	Heading  string `json:"heading"`
	Category string `json:"category"`
	Content  string `json:"content"`
}

// RepositoryADR is a decision record found outside Productize workflow data.
type RepositoryADR struct {
	Identity     string   `json:"identity"`
	SourcePath   string   `json:"source_path"`
	Title        string   `json:"title"`
	Kind         string   `json:"kind,omitempty"`
	Status       string   `json:"status"`
	Date         string   `json:"date,omitempty"`
	Decision     string   `json:"decision,omitempty"`
	Consequences string   `json:"consequences,omitempty"`
	Risks        string   `json:"risks,omitempty"`
	Constraints  string   `json:"constraints,omitempty"`
	Supersedes   []string `json:"supersedes,omitempty"`
	SupersededBy string   `json:"superseded_by,omitempty"`
}

// Summary contains stable inventory counts suitable for CLI and API output.
type Summary struct {
	Checksum               string `json:"checksum"`
	EntriesScanned         int    `json:"entries_scanned"`
	FilesDetected          int    `json:"files_detected"`
	UnitsDetected          int    `json:"units_detected"`
	CommandsDetected       int    `json:"commands_detected"`
	DocumentationDetected  int    `json:"documentation_detected"`
	AutomationDetected     int    `json:"automation_detected"`
	SectionsImported       int    `json:"sections_imported"`
	RepositoryADRsDetected int    `json:"repository_adrs_detected"`
	RepositoryADRsImported int    `json:"repository_adrs_imported"`
	UnresolvedFindings     int    `json:"unresolved_findings"`
}

// Inventory is the normalized result of scanning repository sources.
type Inventory struct {
	Summary           Summary         `json:"summary"`
	Files             []string        `json:"files"`
	TopLevelDirs      []string        `json:"top_level_directories"`
	TopLevelFiles     []string        `json:"top_level_files"`
	Manifests         []string        `json:"manifests"`
	PackageManagers   []string        `json:"package_managers"`
	Units             []Unit          `json:"units"`
	Commands          []Command       `json:"commands"`
	AgentInstructions []string        `json:"agent_instructions"`
	Documentation     []string        `json:"documentation"`
	Automation        []string        `json:"automation"`
	Excerpts          []Excerpt       `json:"excerpts"`
	RepositoryADRs    []RepositoryADR `json:"repository_adrs"`
	Diagnostics       []Diagnostic    `json:"diagnostics"`
}
