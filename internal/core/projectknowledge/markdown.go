package projectknowledge

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/itseffi/productize/internal/core/frontmatter"
)

var adrIdentityPattern = regexp.MustCompile(`(?i)\bADR[-_ ]?(\d+)\b`)

const (
	repositoryADRStatusAccepted   = "accepted"
	repositoryADRStatusDeprecated = "deprecated"
	repositoryADRStatusSuperseded = "superseded"
)

var importHeadings = map[string]string{
	"architecture":  "architecture",
	"components":    "architecture",
	"services":      "architecture",
	"data flow":     "architecture",
	"build":         "conventions",
	"testing":       "conventions",
	"conventions":   "conventions",
	"constraints":   "constraints",
	"compatibility": "constraints",
	"security":      "constraints",
	"requirements":  "constraints",
	"non-goals":     "constraints",
	"non goals":     "constraints",
	"deployment":    "constraints",
}

type markdownHeading struct {
	line  int
	level int
	title string
}

type repositoryADRFrontmatter struct {
	Kind         string   `yaml:"kind"`
	Status       string   `yaml:"status"`
	Date         string   `yaml:"date"`
	Supersedes   []string `yaml:"supersedes"`
	SupersededBy string   `yaml:"superseded_by"`
}

func detectDocumentation(s *scanState) {
	for _, rel := range s.files {
		if !isDocumentationPath(rel) {
			continue
		}
		s.inv.Documentation = append(s.inv.Documentation, rel)
		content, ok := s.readSource(rel)
		if !ok {
			continue
		}
		body := string(content)
		if isADRPath(rel) || (hasMarkdownSection(body, "Status") && hasMarkdownSection(body, "Decision")) {
			continue
		}
		excerpts := extractDocumentExcerpts(body, rel, s.limits.MaxSectionBytes, s)
		if len(excerpts) == 0 {
			s.addDiagnostic(Diagnostic{
				Code:        "documentation_no_importable_sections",
				Severity:    SeverityInfo,
				Path:        rel,
				Message:     "Documentation has no explicitly headed project-knowledge sections.",
				Remediation: "Use a supported explicit heading when this document contains durable project knowledge.",
			})
		}
		s.inv.Excerpts = append(s.inv.Excerpts, excerpts...)
	}
}

func isDocumentationPath(rel string) bool {
	lower := strings.ToLower(rel)
	if !strings.HasSuffix(lower, ".md") {
		return false
	}
	if strings.HasPrefix(lower, "docs/") {
		return true
	}
	if strings.Contains(lower, "/") {
		return false
	}
	base := path.Base(lower)
	return base != "agents.md" && base != "claude.md"
}

func extractDocumentExcerpts(content, sourcePath string, maxBytes int, s *scanState) []Excerpt {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	headings := collectMarkdownHeadings(lines)
	var result []Excerpt
	for index, heading := range headings {
		category, ok := importHeadings[normalizeHeading(heading.title)]
		if !ok {
			continue
		}
		end := len(lines)
		for next := index + 1; next < len(headings); next++ {
			candidate := headings[next]
			_, explicitlyImported := importHeadings[normalizeHeading(candidate.title)]
			if candidate.level <= heading.level || explicitlyImported {
				end = candidate.line
				break
			}
		}
		body := strings.TrimSpace(strings.Join(lines[heading.line+1:end], "\n"))
		if body == "" {
			continue
		}
		body = rebaseImportedMarkdown(body)
		body, truncated := truncateMarkdownUTF8(body, maxBytes)
		if truncated {
			s.addDiagnostic(Diagnostic{
				Code:        "documentation_section_truncated",
				Severity:    SeverityWarning,
				Path:        sourcePath,
				Message:     fmt.Sprintf("Section %q was truncated to %d bytes.", heading.title, maxBytes),
				Remediation: "Split the section or keep only durable project guidance in it.",
			})
		}
		result = append(result, Excerpt{
			Path: sourcePath, Heading: heading.title, Category: category, Content: body,
		})
	}
	return result
}

func collectMarkdownHeadings(lines []string) []markdownHeading {
	result := make([]markdownHeading, 0)
	insideFence := false
	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			insideFence = !insideFence
			continue
		}
		if insideFence {
			continue
		}
		level, title := parseMarkdownHeading(line)
		if level > 0 {
			result = append(result, markdownHeading{line: index, level: level, title: title})
		}
	}
	return result
}

func parseMarkdownHeading(line string) (int, string) {
	trimmed := strings.TrimSpace(line)
	level := 0
	for level < len(trimmed) && trimmed[level] == '#' {
		level++
	}
	if level == 0 || level > 6 || level >= len(trimmed) || trimmed[level] != ' ' {
		return 0, ""
	}
	return level, strings.TrimSpace(strings.TrimRight(trimmed[level+1:], "# "))
}

func normalizeHeading(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.ReplaceAll(value, "_", " ")
	value = strings.ReplaceAll(value, "-", " ")
	return strings.Join(strings.Fields(value), " ")
}

func rebaseImportedMarkdown(content string) string {
	lines := strings.Split(content, "\n")
	insideFence := false
	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			insideFence = !insideFence
			continue
		}
		if insideFence {
			continue
		}
		level, title := parseMarkdownHeading(line)
		if level > 0 {
			level = min(6, 4+level)
			lines[index] = strings.Repeat("#", level) + " " + title
		}
	}
	return strings.Join(lines, "\n")
}

func truncateMarkdownUTF8(value string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(value) <= maxBytes {
		return value, false
	}
	const note = "\n\n[Truncated by Productize]"
	if maxBytes <= len(note) {
		return truncateUTF8Bytes(value, maxBytes), true
	}
	prefix := truncateUTF8Bytes(value, maxBytes-len(note)-4)
	prefix = truncateAtMarkdownLineBoundary(prefix)
	fence := openMarkdownFence(prefix)
	suffix := note
	if fence != "" {
		suffix = "\n" + fence + note
	}
	for len(prefix)+len(suffix) > maxBytes && prefix != "" {
		prefix = truncateUTF8Bytes(prefix, len(prefix)-1)
		prefix = truncateAtMarkdownLineBoundary(prefix)
	}
	return strings.TrimSpace(prefix) + suffix, true
}

func truncateUTF8Bytes(value string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(value) <= maxBytes {
		return value
	}
	end := maxBytes
	for end > 0 && !utf8.ValidString(value[:end]) {
		end--
	}
	return value[:end]
}

func truncateAtMarkdownLineBoundary(value string) string {
	lastNewline := strings.LastIndexByte(value, '\n')
	if lastNewline <= 0 {
		return value
	}
	return value[:lastNewline]
}

func openMarkdownFence(content string) string {
	open := ""
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "```") && !strings.HasPrefix(trimmed, "~~~") {
			continue
		}
		delimiter := trimmed[:3]
		switch open {
		case "":
			open = delimiter
		case delimiter:
			open = ""
		}
	}
	return open
}

func detectRepositoryADRs(s *scanState) {
	for _, rel := range s.files {
		if !strings.HasSuffix(strings.ToLower(rel), ".md") {
			continue
		}
		content, ok := s.readSource(rel)
		if !ok {
			continue
		}
		body := string(content)
		if !isADRPath(rel) && (!hasMarkdownSection(body, "Status") || !hasMarkdownSection(body, "Decision")) {
			continue
		}
		adr, include, diagnostic := parseRepositoryADR(body, rel)
		if diagnostic != nil {
			s.addDiagnostic(*diagnostic)
		}
		if include {
			truncateRepositoryADRSections(&adr, s.limits.MaxSectionBytes, s)
			s.inv.RepositoryADRs = append(s.inv.RepositoryADRs, adr)
		}
	}
	diagnoseADRRelationships(s)
}

func truncateRepositoryADRSections(adr *RepositoryADR, maxBytes int, s *scanState) {
	sections := []struct {
		name  string
		value *string
	}{
		{name: "Decision", value: &adr.Decision},
		{name: "Consequences", value: &adr.Consequences},
		{name: "Risks", value: &adr.Risks},
		{name: "Constraints", value: &adr.Constraints},
	}
	for _, section := range sections {
		truncated, changed := truncateMarkdownUTF8(*section.value, maxBytes)
		if !changed {
			continue
		}
		*section.value = truncated
		s.addDiagnostic(Diagnostic{
			Code:        "repository_adr_section_truncated",
			Severity:    SeverityWarning,
			Path:        adr.SourcePath,
			Message:     fmt.Sprintf("Repository ADR section %q was truncated to %d bytes.", section.name, maxBytes),
			Remediation: "Split the ADR section or keep only durable decision guidance in it.",
		})
	}
}

func isADRPath(rel string) bool {
	segments := strings.Split(strings.ToLower(rel), "/")
	for index, segment := range segments[:len(segments)-1] {
		if segment == "adr" || segment == "adrs" || segment == "decisions" {
			return true
		}
		if segment == "architecture" && index+1 < len(segments)-1 && segments[index+1] == "decisions" {
			return true
		}
	}
	return false
}

func parseRepositoryADR(content, sourcePath string) (RepositoryADR, bool, *Diagnostic) {
	body := content
	var metadata repositoryADRFrontmatter
	parsedBody, err := frontmatter.Parse(content, &metadata)
	if err == nil {
		body = parsedBody
	} else if !errors.Is(err, frontmatter.ErrHeaderNotFound) {
		return RepositoryADR{}, false, &Diagnostic{
			Code: "repository_adr_malformed", Severity: SeverityWarning, Path: sourcePath,
			Message:     "Repository ADR frontmatter could not be parsed: " + err.Error(),
			Remediation: "Fix ADR frontmatter and rerun onboarding.",
		}
	}
	statusValue := metadata.Status
	if strings.TrimSpace(statusValue) == "" {
		statusValue = extractSection(body, "Status")
	}
	status, supersededBy := normalizeRepositoryADRStatus(statusValue)
	if status == "" {
		return RepositoryADR{}, false, &Diagnostic{
			Code: "repository_adr_status_unknown", Severity: SeverityWarning, Path: sourcePath,
			Message:     "Repository ADR has an unrecognized or missing status.",
			Remediation: "Use accepted, proposed, rejected, deprecated, or superseded status.",
		}
	}
	if supersededBy == "" {
		supersededBy = normalizeADRReference(metadata.SupersededBy)
	}
	if supersededBy == "" {
		supersededBy = normalizeADRReference(extractSection(body, "Superseded By"))
	}
	decision := extractSection(body, "Decision")
	if strings.TrimSpace(decision) == "" {
		return RepositoryADR{}, false, &Diagnostic{
			Code: "repository_adr_decision_missing", Severity: SeverityWarning, Path: sourcePath,
			Message:     "Repository ADR has no Decision section content.",
			Remediation: "Add an explicit Decision section and rerun onboarding.",
		}
	}
	title := extractMarkdownTitle(body, path.Base(sourcePath))
	identity := repositoryADRIdentity(sourcePath, title)
	supersedes := append([]string(nil), metadata.Supersedes...)
	supersedes = append(supersedes, extractADRReferences(extractSection(body, "Supersedes"))...)
	for index := range supersedes {
		supersedes[index] = normalizeADRReference(supersedes[index])
	}
	supersedes = normalizeStrings(supersedes)
	return RepositoryADR{
		Identity: identity, SourcePath: sourcePath, Title: title,
		Kind: strings.ToLower(strings.TrimSpace(metadata.Kind)), Status: status,
		Date: strings.TrimSpace(metadata.Date), Decision: rebaseImportedMarkdown(strings.TrimSpace(decision)),
		Consequences: rebaseImportedMarkdown(strings.TrimSpace(extractSection(body, "Consequences"))),
		Risks:        rebaseImportedMarkdown(strings.TrimSpace(extractSection(body, "Risks"))),
		Constraints:  rebaseImportedMarkdown(strings.TrimSpace(extractSection(body, "Constraints"))),
		Supersedes:   supersedes, SupersededBy: supersededBy,
	}, true, nil
}

func normalizeRepositoryADRStatus(value string) (string, string) {
	value = firstMarkdownValue(value)
	value = strings.Trim(value, "[] `*_")
	lower := strings.ToLower(value)
	const prefix = "superseded by "
	if strings.HasPrefix(lower, prefix) {
		return repositoryADRStatusSuperseded, normalizeADRReference(strings.TrimSpace(value[len(prefix):]))
	}
	switch lower {
	case repositoryADRStatusAccepted, "proposed", "rejected", repositoryADRStatusDeprecated,
		repositoryADRStatusSuperseded:
		return lower, ""
	default:
		return "", ""
	}
}

func isCanonicalADRStatus(status string) bool {
	return status == repositoryADRStatusAccepted || status == repositoryADRStatusDeprecated ||
		status == repositoryADRStatusSuperseded
}

func repositoryADRIdentity(sourcePath, title string) string {
	for _, candidate := range []string{path.Base(sourcePath), title} {
		match := adrIdentityPattern.FindStringSubmatch(candidate)
		if len(match) == 2 {
			return "ADR-" + match[1]
		}
	}
	return strings.ToUpper(strings.TrimSuffix(path.Base(sourcePath), path.Ext(sourcePath)))
}

func normalizeADRReference(value string) string {
	match := adrIdentityPattern.FindStringSubmatch(value)
	if len(match) == 2 {
		return "ADR-" + match[1]
	}
	return strings.ToUpper(strings.TrimSpace(strings.Trim(value, "`[]()")))
}

func extractADRReferences(value string) []string {
	matches := adrIdentityPattern.FindAllStringSubmatch(value, -1)
	result := make([]string, 0, len(matches))
	for _, match := range matches {
		if len(match) == 2 {
			result = append(result, "ADR-"+match[1])
		}
	}
	return result
}

func diagnoseADRRelationships(s *scanState) {
	identities := make(map[string][]string)
	for index := range s.inv.RepositoryADRs {
		adr := &s.inv.RepositoryADRs[index]
		identities[adr.Identity] = append(identities[adr.Identity], adr.SourcePath)
	}
	keys := sortedMapKeys(identities)
	for _, identity := range keys {
		paths := identities[identity]
		sort.Strings(paths)
		if len(paths) < 2 {
			continue
		}
		for _, sourcePath := range paths {
			message := fmt.Sprintf(
				"Repository ADR identity %s is also used by %s.",
				identity,
				strings.Join(paths, ", "),
			)
			s.addDiagnostic(Diagnostic{
				Code:        "repository_adr_duplicate_identity",
				Severity:    SeverityWarning,
				Path:        sourcePath,
				Message:     message,
				Remediation: "Assign a unique ADR identifier; Productize retained every conflicting record.",
			})
		}
	}
	for index := range s.inv.RepositoryADRs {
		adr := &s.inv.RepositoryADRs[index]
		references := append([]string(nil), adr.Supersedes...)
		if adr.SupersededBy != "" {
			references = append(references, adr.SupersededBy)
		}
		for _, reference := range normalizeStrings(references) {
			if len(identities[reference]) > 0 {
				continue
			}
			s.addDiagnostic(Diagnostic{
				Code: "repository_adr_reference_unresolved", Severity: SeverityWarning, Path: adr.SourcePath,
				Message:     fmt.Sprintf("Repository ADR reference %s could not be resolved.", reference),
				Remediation: "Add the referenced ADR or correct the supersession reference.",
			})
		}
	}
}

func hasMarkdownSection(content, title string) bool {
	return extractSection(content, title) != ""
}

func extractSection(content, title string) string {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	headings := collectMarkdownHeadings(lines)
	for index, heading := range headings {
		if !strings.EqualFold(strings.TrimSpace(heading.title), title) {
			continue
		}
		end := len(lines)
		for next := index + 1; next < len(headings); next++ {
			if headings[next].level <= heading.level {
				end = headings[next].line
				break
			}
		}
		return strings.TrimSpace(strings.Join(lines[heading.line+1:end], "\n"))
	}
	return ""
}

func extractMarkdownTitle(content, fallback string) string {
	for _, heading := range collectMarkdownHeadings(strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")) {
		if heading.level == 1 {
			return heading.title
		}
	}
	return fallback
}

func firstMarkdownValue(content string) string {
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		value := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
		if value != "" {
			return value
		}
	}
	return ""
}
