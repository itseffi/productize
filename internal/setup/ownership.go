package setup

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const ownershipManifestSchemaVersion = 1

// OwnershipManifest records Productize-managed skill installations without
// acting as a source of skill content.
type OwnershipManifest struct {
	SchemaVersion int              `json:"schema_version"`
	Entries       []OwnershipEntry `json:"entries"`
}

// OwnershipEntry identifies one setup-managed agent/skill mapping.
type OwnershipEntry struct {
	Scope    InstallScope `json:"scope"`
	Agent    string       `json:"agent"`
	Skill    string       `json:"skill"`
	Target   string       `json:"target"`
	Mode     InstallMode  `json:"mode"`
	Checksum string       `json:"installed_content_checksum"`
}

// OwnershipManifestPath returns the setup ownership manifest for one scope.
func OwnershipManifestPath(options ResolverOptions, global bool) (string, error) {
	env, err := resolveEnvironment(options)
	if err != nil {
		return "", err
	}
	base := env.cwd
	if global {
		base = env.homeDir
	}
	return filepath.Join(base, ".productize", "catalog", "setup-ownership.json"), nil
}

// ReadOwnershipManifest loads setup ownership metadata. A missing manifest is
// represented by an empty schema-versioned manifest.
func ReadOwnershipManifest(options ResolverOptions, global bool) (OwnershipManifest, error) {
	path, err := OwnershipManifestPath(options, global)
	if err != nil {
		return OwnershipManifest{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return OwnershipManifest{SchemaVersion: ownershipManifestSchemaVersion, Entries: []OwnershipEntry{}}, nil
		}
		return OwnershipManifest{}, fmt.Errorf("read setup ownership manifest: %w", err)
	}
	var manifest OwnershipManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return OwnershipManifest{}, fmt.Errorf("decode setup ownership manifest: %w", err)
	}
	if manifest.SchemaVersion != ownershipManifestSchemaVersion {
		return OwnershipManifest{}, fmt.Errorf(
			"unsupported setup ownership manifest schema %d",
			manifest.SchemaVersion,
		)
	}
	if manifest.Entries == nil {
		manifest.Entries = []OwnershipEntry{}
	}
	sortOwnershipEntries(manifest.Entries)
	return manifest, nil
}

// RecordSkillOwnership records successful skill materializations for every
// agent represented by each deduplicated physical preview.
func RecordSkillOwnership(
	options ResolverOptions,
	global bool,
	requestedMode InstallMode,
	previews []PreviewItem,
	successes []SuccessItem,
) error {
	manifest, err := ReadOwnershipManifest(options, global)
	if err != nil {
		return err
	}
	env, err := resolveEnvironment(options)
	if err != nil {
		return err
	}
	base := env.cwd
	if global {
		base = env.homeDir
	}
	successByTarget := make(map[string]SuccessItem, len(successes))
	for i := range successes {
		target := successes[i].TargetPath
		if strings.TrimSpace(target) == "" {
			target = successes[i].Path
		}
		successByTarget[ownershipTargetKey(successes[i].Skill.Name, target)] = successes[i]
	}

	entries := append([]OwnershipEntry(nil), manifest.Entries...)
	for i := range previews {
		preview := previews[i]
		success, ok := successByTarget[ownershipTargetKey(preview.Skill.Name, preview.TargetPath)]
		if !ok {
			continue
		}
		checksum, err := checksumInstalledDirectory(preview.TargetPath)
		if err != nil {
			return fmt.Errorf("checksum installed skill %q: %w", preview.Skill.Name, err)
		}
		target, err := filepath.Rel(base, preview.TargetPath)
		if err != nil {
			return fmt.Errorf("make ownership target relative: %w", err)
		}
		mode := requestedMode
		if success.SymlinkFailed || samePath(preview.CanonicalPath, preview.TargetPath) {
			mode = InstallModeCopy
		}
		agents := append([]string(nil), preview.AgentNames...)
		if len(agents) == 0 {
			agents = []string{preview.Agent.Name}
		}
		for _, agentName := range agents {
			entries = upsertOwnershipEntry(entries, OwnershipEntry{
				Scope:    installScopeForGlobal(global),
				Agent:    agentName,
				Skill:    preview.Skill.Name,
				Target:   filepath.ToSlash(target),
				Mode:     mode,
				Checksum: checksum,
			})
		}
	}
	manifest.Entries = entries
	path, err := OwnershipManifestPath(options, global)
	if err != nil {
		return err
	}
	return writeOwnershipManifest(path, manifest)
}

func upsertOwnershipEntry(entries []OwnershipEntry, desired OwnershipEntry) []OwnershipEntry {
	key := ownershipEntryKey(desired)
	for i := range entries {
		if ownershipEntryKey(entries[i]) == key {
			entries[i] = desired
			sortOwnershipEntries(entries)
			return entries
		}
	}
	entries = append(entries, desired)
	sortOwnershipEntries(entries)
	return entries
}

func ownershipEntryKey(entry OwnershipEntry) string {
	return strings.Join(
		[]string{string(entry.Scope), entry.Agent, entry.Skill, entry.Target},
		"\x00",
	)
}

func ownershipTargetKey(skill, target string) string {
	return skill + "\x00" + filepath.Clean(target)
}

func sortOwnershipEntries(entries []OwnershipEntry) {
	slices.SortFunc(entries, func(left, right OwnershipEntry) int {
		return strings.Compare(ownershipEntryKey(left), ownershipEntryKey(right))
	})
}

func writeOwnershipManifest(path string, manifest OwnershipManifest) error {
	manifest.SchemaVersion = ownershipManifestSchemaVersion
	sortOwnershipEntries(manifest.Entries)
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("encode setup ownership manifest: %w", err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create setup ownership directory: %w", err)
	}
	temp, err := os.CreateTemp(dir, ".setup-ownership-*.tmp")
	if err != nil {
		return fmt.Errorf("create setup ownership temporary file: %w", err)
	}
	tempPath := temp.Name()
	defer func() {
		_ = os.Remove(tempPath)
	}()
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return fmt.Errorf("set setup ownership permissions: %w", err)
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write setup ownership temporary file: %w", err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return fmt.Errorf("sync setup ownership temporary file: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close setup ownership temporary file: %w", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		return fmt.Errorf("replace setup ownership manifest: %w", err)
	}
	return nil
}

func checksumInstalledDirectory(path string) (string, error) {
	files, err := snapshotInstalledFiles(resolveInstalledPath(path), "skill")
	if err != nil {
		return "", err
	}
	return checksumFileSnapshot(files), nil
}

func checksumFileSnapshot(files map[string][]byte) string {
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	hash := sha256.New()
	var size [8]byte
	for _, path := range paths {
		binary.BigEndian.PutUint64(size[:], uint64(len(path)))
		_, _ = hash.Write(size[:])
		_, _ = hash.Write([]byte(path))
		binary.BigEndian.PutUint64(size[:], uint64(len(files[path])))
		_, _ = hash.Write(size[:])
		_, _ = hash.Write(files[path])
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func installScopeForGlobal(global bool) InstallScope {
	if global {
		return InstallScopeGlobal
	}
	return InstallScopeProject
}
