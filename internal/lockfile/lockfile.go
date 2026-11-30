package lockfile

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const SchemaVersion = 2

// Entry records a single installed skill managed by skillctl.
type Entry struct {
	Name        string    `json:"name"`
	TreeHash    string    `json:"treeHash"`
	Digest      string    `json:"digest"`     // "sha256:<hex>" of <name>.tgz
	PackageURL  string    `json:"packageUrl"` // e.g. "packages/bark-notify.tgz"
	Profile     string    `json:"profile,omitempty"`
	Provider    string    `json:"provider"`
	Bucket      string    `json:"bucket"`
	InstallMode string    `json:"installMode"` // "symlink" | "copy"
	Agents      []string  `json:"agents"`
	InstalledAt time.Time `json:"installedAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// File represents `.skillctl-lock.json` (global) or `skillctl-lock.json` (project).
type File struct {
	Version int              `json:"version"`
	Skills  map[string]Entry `json:"skills"`
}

// ResolvePath returns the lockfile path for global or project scope.
func ResolvePath(global bool, baseDir string) string {
	if global {
		return filepath.Join(baseDir, ".agents", ".skillctl-lock.json")
	}
	return filepath.Join(baseDir, "skillctl-lock.json")
}

// Load reads the lockfile from path, returning an initialized empty File if it does not exist yet.
func Load(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &File{
				Version: SchemaVersion,
				Skills:  make(map[string]Entry),
			}, nil
		}
		return nil, err
	}
	var lf File
	if err := json.Unmarshal(data, &lf); err != nil {
		return nil, err
	}
	lf.Version = SchemaVersion
	if lf.Skills == nil {
		lf.Skills = make(map[string]Entry)
	}
	return &lf, nil
}

// Save writes the lockfile atomically with indented formatting.
func Save(path string, lf *File) error {
	lf.Version = SchemaVersion
	if lf.Skills == nil {
		lf.Skills = make(map[string]Entry)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(lf, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(filepath.Dir(path), ".lock-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName)
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
