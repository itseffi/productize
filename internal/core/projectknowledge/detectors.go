package projectknowledge

import (
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v3"
)

const (
	goModuleManifest      = "go.mod"
	goWorkspaceManifest   = "go.work"
	cargoManifestName     = "cargo.toml"
	pythonProjectManifest = "pyproject.toml"
	pythonPipfileManifest = "pipfile"
	pythonRequirements    = "requirements.txt"
)

type detector interface {
	detect(*scanState, string)
}

type detectorFunc func(*scanState, string)

func (fn detectorFunc) detect(state *scanState, rel string) {
	fn(state, rel)
}

func (s *scanState) detect() {
	detectors := []detector{
		detectorFunc(detectManifest),
		detectorFunc(detectGo),
		detectorFunc(detectNode),
		detectorFunc(detectPython),
		detectorFunc(detectRust),
		detectorFunc(detectTooling),
		detectorFunc(detectCI),
		detectorFunc(detectInstructions),
	}
	for _, rel := range s.files {
		for _, item := range detectors {
			item.detect(s, rel)
		}
	}
	detectDocumentation(s)
	detectRepositoryADRs(s)
}

func detectManifest(s *scanState, rel string) {
	name := strings.ToLower(path.Base(rel))
	if !isManifestName(name) {
		return
	}
	s.inv.Manifests = append(s.inv.Manifests, rel)
	manager := packageManagerForManifest(name)
	if manager != "" {
		s.inv.PackageManagers = append(s.inv.PackageManagers, manager)
	}
}

func isManifestName(name string) bool {
	switch name {
	case goModuleManifest, "go.sum", goWorkspaceManifest, "go.work.sum", "package.json", "pnpm-workspace.yaml",
		"pnpm-lock.yaml", "package-lock.json", "yarn.lock", "bun.lock", "bun.lockb", cargoManifestName,
		"cargo.lock", pythonProjectManifest, pythonRequirements, "poetry.lock", "uv.lock", "pdm.lock",
		pythonPipfileManifest, "pipfile.lock", "makefile", "gnumakefile", "justfile", "dockerfile",
		"compose.yml", "compose.yaml", "docker-compose.yml", "docker-compose.yaml", "tsconfig.json",
		"deno.json", "deno.jsonc", "ruff.toml", "tox.ini":
		return true
	default:
		return false
	}
}

func packageManagerForManifest(name string) string {
	switch name {
	case goModuleManifest, goWorkspaceManifest:
		return "go"
	case "pnpm-workspace.yaml", "pnpm-lock.yaml":
		return "pnpm"
	case "package-lock.json":
		return "npm"
	case "yarn.lock":
		return "yarn"
	case "bun.lock", "bun.lockb":
		return "bun"
	case cargoManifestName, "cargo.lock":
		return "cargo"
	case "poetry.lock":
		return "poetry"
	case "uv.lock":
		return "uv"
	case "pdm.lock":
		return "pdm"
	case pythonPipfileManifest, "pipfile.lock":
		return "pipenv"
	case pythonRequirements:
		return "pip"
	default:
		return ""
	}
}

func detectGo(s *scanState, rel string) {
	name := path.Base(rel)
	if name != goModuleManifest && name != goWorkspaceManifest {
		return
	}
	if _, ok := s.readSource(rel); !ok {
		return
	}
	dir := relativeDir(rel)
	unit := s.ensureUnit(dir, "go")
	unit.Manifests = append(unit.Manifests, rel)
	if name == goWorkspaceManifest {
		unit.Frameworks = append(unit.Frameworks, "Go workspace")
	}
	s.addUnitCommand(unit, "build", "go build ./...")
	s.addUnitCommand(unit, "test", "go test ./...")
}

type nodeManifest struct {
	Scripts         map[string]string `json:"scripts"`
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
	Workspaces      json.RawMessage   `json:"workspaces"`
}

func detectNode(s *scanState, rel string) {
	if path.Base(rel) != "package.json" {
		return
	}
	content, ok := s.readSource(rel)
	if !ok {
		return
	}
	var manifest nodeManifest
	if err := json.Unmarshal(content, &manifest); err != nil {
		s.manifestDiagnostic(rel, "Node package manifest", err)
		return
	}
	dir := relativeDir(rel)
	unit := s.ensureUnit(dir, "node")
	unit.Manifests = append(unit.Manifests, rel)
	manager := s.nodePackageManager(dir)
	s.inv.PackageManagers = append(s.inv.PackageManagers, manager)
	unit.Frameworks = append(unit.Frameworks, detectNodeFrameworks(manifest)...)
	if len(manifest.Workspaces) > 0 && string(manifest.Workspaces) != "null" {
		unit.Frameworks = append(unit.Frameworks, "Node workspace")
	}
	for _, script := range sortedMapKeys(manifest.Scripts) {
		kind, include := classifyScript(script)
		if !include {
			continue
		}
		s.addUnitCommand(unit, kind, nodeRunCommand(manager, script))
	}
}

func detectNodeFrameworks(manifest nodeManifest) []string {
	dependencies := make(map[string]string, len(manifest.Dependencies)+len(manifest.DevDependencies))
	for name, version := range manifest.Dependencies {
		dependencies[name] = version
	}
	for name, version := range manifest.DevDependencies {
		dependencies[name] = version
	}
	candidates := []struct {
		dependency string
		framework  string
	}{
		{"@angular/core", "Angular"},
		{"@nestjs/core", "NestJS"},
		{"@remix-run/react", "Remix"},
		{"@sveltejs/kit", "SvelteKit"},
		{"astro", "Astro"},
		{"express", "Express"},
		{"fastify", "Fastify"},
		{"next", "Next.js"},
		{"nuxt", "Nuxt"},
		{"react", "React"},
		{"svelte", "Svelte"},
		{"vite", "Vite"},
		{"vue", "Vue"},
	}
	var frameworks []string
	for _, candidate := range candidates {
		if _, ok := dependencies[candidate.dependency]; ok {
			frameworks = append(frameworks, candidate.framework)
		}
	}
	return frameworks
}

func (s *scanState) nodePackageManager(dir string) string {
	for current := dir; ; current = parentRelativeDir(current) {
		for _, candidate := range []struct {
			file    string
			manager string
		}{
			{"pnpm-lock.yaml", "pnpm"}, {"yarn.lock", "yarn"}, {"bun.lock", "bun"},
			{"bun.lockb", "bun"}, {"package-lock.json", "npm"},
		} {
			if s.fileSet[joinRelative(current, candidate.file)] {
				return candidate.manager
			}
		}
		if current == "." {
			break
		}
	}
	return "npm"
}

func classifyScript(script string) (string, bool) {
	lower := strings.ToLower(script)
	switch {
	case lower == "test" || strings.HasPrefix(lower, "test:"):
		return "test", true
	case lower == "build" || lower == "verify" || lower == "lint" || lower == "format" ||
		lower == "typecheck" || lower == "check" || lower == "dev" || lower == "start":
		return lower, true
	default:
		return "", false
	}
}

func nodeRunCommand(manager, script string) string {
	switch manager {
	case "pnpm", "yarn":
		return manager + " " + script
	case "bun":
		return "bun run " + script
	default:
		return "npm run " + script
	}
}

func detectPython(s *scanState, rel string) {
	name := strings.ToLower(path.Base(rel))
	if name != pythonProjectManifest && name != pythonRequirements && name != pythonPipfileManifest {
		return
	}
	content, ok := s.readSource(rel)
	if !ok {
		return
	}
	if name != pythonProjectManifest {
		detectStandalonePythonManifest(s, rel, name, content)
		return
	}
	var manifest map[string]any
	if err := toml.Unmarshal(content, &manifest); err != nil {
		s.manifestDiagnostic(rel, "Python project manifest", err)
		return
	}
	dir := relativeDir(rel)
	unit := s.ensureUnit(dir, "python")
	unit.Manifests = append(unit.Manifests, rel)
	project, _ := tomlTable(manifest, "project")
	dependencies := tomlStringSlice(project["dependencies"])
	tool, _ := tomlTable(manifest, "tool")
	poetry, _ := tomlTable(tool, "poetry")
	poetryDependencies, _ := tomlTable(poetry, "dependencies")
	for name := range poetryDependencies {
		dependencies = append(dependencies, name)
	}
	unit.Frameworks = append(unit.Frameworks, detectPythonFrameworks(dependencies)...)
	uv, _ := tomlTable(tool, "uv")
	if _, ok := tomlTable(uv, "workspace"); ok {
		unit.Frameworks = append(unit.Frameworks, "Python workspace")
	}
	s.addUnitCommand(unit, "build", "python -m build")
	if _, ok := tomlTable(tool, "pytest"); ok || containsDependency(dependencies, "pytest") {
		s.addUnitCommand(unit, "test", "pytest")
	}
	if _, ok := tomlTable(tool, "ruff"); ok || containsDependency(dependencies, "ruff") {
		s.addUnitCommand(unit, "lint", "ruff check .")
	}
	manager := s.pythonPackageManager(dir)
	if manager != "" {
		s.inv.PackageManagers = append(s.inv.PackageManagers, manager)
	}
}

func detectStandalonePythonManifest(s *scanState, rel, name string, content []byte) {
	dependencies := make([]string, 0)
	switch name {
	case "requirements.txt":
		for _, line := range strings.Split(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n") {
			line = strings.TrimSpace(strings.SplitN(line, "#", 2)[0])
			if line != "" && !strings.HasPrefix(line, "-") {
				dependencies = append(dependencies, line)
			}
		}
	case pythonPipfileManifest:
		var manifest map[string]any
		if err := toml.Unmarshal(content, &manifest); err != nil {
			s.manifestDiagnostic(rel, "Python Pipfile", err)
			return
		}
		for _, tableName := range []string{"packages", "dev-packages"} {
			table, _ := tomlTable(manifest, tableName)
			for dependency := range table {
				dependencies = append(dependencies, dependency)
			}
		}
	}
	dir := relativeDir(rel)
	unit := s.ensureUnit(dir, "python")
	unit.Manifests = append(unit.Manifests, rel)
	unit.Frameworks = append(unit.Frameworks, detectPythonFrameworks(dependencies)...)
	if containsDependency(dependencies, "pytest") {
		s.addUnitCommand(unit, "test", "pytest")
	}
	manager := s.pythonPackageManager(dir)
	if manager != "" {
		s.inv.PackageManagers = append(s.inv.PackageManagers, manager)
	}
}

func detectPythonFrameworks(dependencies []string) []string {
	candidates := []struct {
		dependency string
		framework  string
	}{
		{"django", "Django"}, {"fastapi", "FastAPI"}, {"flask", "Flask"},
		{"pydantic", "Pydantic"}, {"pytest", "pytest"}, {"sqlalchemy", "SQLAlchemy"},
	}
	var result []string
	for _, candidate := range candidates {
		if containsDependency(dependencies, candidate.dependency) {
			result = append(result, candidate.framework)
		}
	}
	return result
}

func containsDependency(dependencies []string, want string) bool {
	for _, dependency := range dependencies {
		name := strings.ToLower(strings.TrimSpace(dependency))
		for index, char := range name {
			if char == ' ' || char == '<' || char == '>' || char == '=' || char == '~' || char == '!' || char == '[' {
				name = name[:index]
				break
			}
		}
		if name == want {
			return true
		}
	}
	return false
}

func (s *scanState) pythonPackageManager(dir string) string {
	for current := dir; ; current = parentRelativeDir(current) {
		for _, candidate := range []struct {
			file    string
			manager string
		}{
			{"uv.lock", "uv"}, {"poetry.lock", "poetry"}, {"pdm.lock", "pdm"},
			{"Pipfile.lock", "pipenv"}, {"Pipfile", "pipenv"}, {pythonRequirements, "pip"},
		} {
			if s.fileSet[joinRelative(current, candidate.file)] {
				return candidate.manager
			}
		}
		if current == "." {
			break
		}
	}
	return "pip"
}

func detectRust(s *scanState, rel string) {
	if strings.ToLower(path.Base(rel)) != cargoManifestName {
		return
	}
	content, ok := s.readSource(rel)
	if !ok {
		return
	}
	var manifest map[string]any
	if err := toml.Unmarshal(content, &manifest); err != nil {
		s.manifestDiagnostic(rel, "Rust package manifest", err)
		return
	}
	dir := relativeDir(rel)
	unit := s.ensureUnit(dir, "rust")
	unit.Manifests = append(unit.Manifests, rel)
	if _, ok := tomlTable(manifest, "workspace"); ok {
		unit.Frameworks = append(unit.Frameworks, "Cargo workspace")
	}
	dependencies, _ := tomlTable(manifest, "dependencies")
	for dependency, framework := range map[string]string{
		"actix-web": "Actix Web", "axum": "Axum", "rocket": "Rocket", "tokio": "Tokio",
	} {
		if _, ok := dependencies[dependency]; ok {
			unit.Frameworks = append(unit.Frameworks, framework)
		}
	}
	s.addUnitCommand(unit, "build", "cargo build")
	s.addUnitCommand(unit, "test", "cargo test")
}

func tomlTable(values map[string]any, key string) (map[string]any, bool) {
	value, ok := values[key]
	if !ok {
		return nil, false
	}
	table, ok := value.(map[string]any)
	return table, ok
}

func tomlStringSlice(value any) []string {
	values, ok := value.([]any)
	if !ok {
		return nil
	}
	result := make([]string, 0, len(values))
	for _, item := range values {
		text, ok := item.(string)
		if ok {
			result = append(result, text)
		}
	}
	return result
}

func detectTooling(s *scanState, rel string) {
	name := strings.ToLower(path.Base(rel))
	dir := relativeDir(rel)
	switch name {
	case "makefile", "gnumakefile":
		content, ok := s.readSource(rel)
		if !ok {
			return
		}
		for _, line := range strings.Split(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n") {
			target, ok := makeTarget(line)
			if !ok {
				continue
			}
			kind, include := classifyScript(target)
			if include {
				s.addCommand(Command{WorkingDirectory: dir, Kind: kind, Command: "make " + target})
			}
		}
	case "justfile":
		content, ok := s.readSource(rel)
		if !ok {
			return
		}
		for _, line := range strings.Split(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n") {
			target, ok := makeTarget(line)
			if !ok {
				continue
			}
			kind, include := classifyScript(target)
			if include {
				s.addCommand(Command{WorkingDirectory: dir, Kind: kind, Command: "just " + target})
			}
		}
	case "dockerfile":
		s.addCommand(Command{WorkingDirectory: dir, Kind: "build", Command: "docker build ."})
	case "compose.yml", "compose.yaml", "docker-compose.yml", "docker-compose.yaml":
		detectComposeServices(s, rel)
		s.addCommand(Command{WorkingDirectory: dir, Kind: "dev", Command: "docker compose up"})
	}
}

type composeManifest struct {
	Services map[string]composeService `yaml:"services"`
}

type composeService struct {
	Build any    `yaml:"build"`
	Image string `yaml:"image"`
}

func detectComposeServices(s *scanState, rel string) {
	content, ok := s.readSource(rel)
	if !ok {
		return
	}
	var manifest composeManifest
	if err := yaml.Unmarshal(content, &manifest); err != nil {
		s.manifestDiagnostic(rel, "Docker Compose manifest", err)
		return
	}
	dir := relativeDir(rel)
	for _, serviceName := range sortedMapKeys(manifest.Services) {
		service := manifest.Services[serviceName]
		servicePath, valid := composeServiceProjectPath(dir, service.Build)
		if !valid {
			s.addDiagnostic(Diagnostic{
				Code:     "compose_build_context_outside_repository",
				Severity: SeverityWarning,
				Path:     rel,
				Message: fmt.Sprintf(
					"Compose service %q uses a build context outside the repository.",
					serviceName,
				),
				Remediation: "Use a repository-relative build context or exclude this Compose manifest.",
			})
			servicePath = dir
		}
		unit := s.ensureNamedUnit(servicePath, "container", serviceName)
		unit.Manifests = append(unit.Manifests, rel)
		unit.Frameworks = append(unit.Frameworks, "Docker Compose")
		if strings.TrimSpace(service.Image) != "" {
			unit.Frameworks = append(unit.Frameworks, "Container image")
		}
		command := Command{
			WorkingDirectory: dir,
			Kind:             "dev",
			Command:          "docker compose up " + serviceName,
		}
		unit.Commands = append(unit.Commands, command)
		s.addCommand(command)
	}
}

func composeServiceProjectPath(dir string, build any) (string, bool) {
	contextPath := ""
	switch value := build.(type) {
	case string:
		contextPath = value
	case map[string]any:
		if candidate, ok := value["context"].(string); ok {
			contextPath = candidate
		}
	}
	contextPath = filepath.ToSlash(strings.TrimSpace(contextPath))
	if contextPath == "" || contextPath == "." {
		return dir, true
	}
	if filepath.IsAbs(contextPath) || path.IsAbs(contextPath) {
		return "", false
	}
	joined := path.Clean(joinRelative(dir, contextPath))
	if joined == ".." || strings.HasPrefix(joined, "../") {
		return "", false
	}
	return joined, true
}

func makeTarget(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(line, "\t") {
		return "", false
	}
	index := strings.Index(trimmed, ":")
	if index <= 0 {
		return "", false
	}
	target := strings.TrimSpace(trimmed[:index])
	if target == "" || strings.ContainsAny(target, " \t$") || strings.HasPrefix(target, ".") {
		return "", false
	}
	return target, true
}

func detectInstructions(s *scanState, rel string) {
	lower := strings.ToLower(rel)
	base := strings.ToLower(path.Base(rel))
	if base == "agents.md" || base == "claude.md" || base == ".cursorrules" ||
		lower == ".github/copilot-instructions.md" ||
		(strings.HasPrefix(lower, ".cursor/rules/") && strings.HasSuffix(lower, ".md")) ||
		(strings.HasPrefix(lower, ".codex/") && strings.HasSuffix(lower, ".md")) {
		s.inv.AgentInstructions = append(s.inv.AgentInstructions, rel)
	}
}

func detectCI(s *scanState, rel string) {
	lower := strings.ToLower(rel)
	if (strings.HasPrefix(lower, ".github/workflows/") && isYAMLPath(lower)) ||
		lower == ".gitlab-ci.yml" || lower == ".gitlab-ci.yaml" ||
		lower == ".circleci/config.yml" || lower == ".circleci/config.yaml" ||
		lower == "azure-pipelines.yml" || lower == "azure-pipelines.yaml" ||
		lower == ".buildkite/pipeline.yml" || lower == ".buildkite/pipeline.yaml" {
		s.inv.Automation = append(s.inv.Automation, rel)
	}
}

func isYAMLPath(value string) bool {
	return strings.HasSuffix(value, ".yml") || strings.HasSuffix(value, ".yaml")
}

func (s *scanState) ensureUnit(dir, ecosystem string) *Unit {
	return s.ensureNamedUnit(dir, ecosystem, "")
}

func (s *scanState) ensureNamedUnit(dir, ecosystem, name string) *Unit {
	key := strings.Join([]string{dir, ecosystem, name}, "\x00")
	if index, ok := s.unitIndex[key]; ok {
		return &s.inv.Units[index]
	}
	s.inv.Units = append(s.inv.Units, Unit{Path: dir, Name: name, Ecosystem: ecosystem})
	index := len(s.inv.Units) - 1
	s.unitIndex[key] = index
	return &s.inv.Units[index]
}

func (s *scanState) addUnitCommand(unit *Unit, kind, command string) {
	item := Command{WorkingDirectory: unit.Path, Kind: kind, Command: command}
	unit.Commands = append(unit.Commands, item)
	s.addCommand(item)
}

func (s *scanState) addCommand(command Command) {
	s.inv.Commands = append(s.inv.Commands, command)
}

func (s *scanState) manifestDiagnostic(rel, kind string, err error) {
	s.addDiagnostic(Diagnostic{
		Code:        "manifest_malformed",
		Severity:    SeverityWarning,
		Path:        rel,
		Message:     fmt.Sprintf("%s could not be parsed: %v", kind, err),
		Remediation: "Fix the manifest syntax and rerun onboarding.",
	})
}

func relativeDir(rel string) string {
	dir := path.Dir(rel)
	if dir == "" || dir == "/" {
		return "."
	}
	return dir
}

func parentRelativeDir(dir string) string {
	if dir == "." {
		return "."
	}
	parent := path.Dir(dir)
	if parent == "" || parent == "/" {
		return "."
	}
	return parent
}

func joinRelative(dir, file string) string {
	if dir == "." {
		return file
	}
	return path.Join(dir, file)
}

func sortedMapKeys[V any](values map[string]V) []string {
	result := make([]string, 0, len(values))
	for key := range values {
		result = append(result, key)
	}
	sort.Strings(result)
	return result
}
