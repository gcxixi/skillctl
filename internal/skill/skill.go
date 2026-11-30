package skill

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

var validSkillNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

// Frontmatter represents YAML metadata parsed from the top of SKILL.md.
type Frontmatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	Version     string `yaml:"version"`
}

// LocalSkill describes a skill directory discovered on the local filesystem.
type LocalSkill struct {
	Name        string
	Description string
	Version     string
	Dir         string
	TreeHash    string
	FileCount   int
	TotalBytes  int64
}

// ValidateName checks that a skill name is safe for filesystem paths and object keys.
func ValidateName(name string) error {
	if !validSkillNameRe.MatchString(name) || strings.Contains(name, "..") {
		return fmt.Errorf("invalid skill name %q: must match [a-zA-Z0-9._-] and start with alphanumeric", name)
	}
	return nil
}

// ParseSkillMD reads SKILL.md and extracts optional YAML frontmatter.
func ParseSkillMD(skillMDPath string) (*Frontmatter, error) {
	data, err := os.ReadFile(skillMDPath)
	if err != nil {
		return nil, err
	}
	return ParseFrontmatterBytes(data)
}

// ParseFrontmatterBytes extracts YAML frontmatter delimited by `---` lines.
func ParseFrontmatterBytes(data []byte) (*Frontmatter, error) {
	normalized := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	if !bytes.HasPrefix(normalized, []byte("---\n")) {
		return &Frontmatter{}, nil
	}
	rest := normalized[4:]
	endIdx := bytes.Index(rest, []byte("\n---\n"))
	if endIdx < 0 {
		if bytes.HasSuffix(rest, []byte("\n---")) {
			endIdx = len(rest) - 4
		} else {
			return &Frontmatter{}, nil
		}
	}
	var fm Frontmatter
	if err := yaml.Unmarshal(rest[:endIdx], &fm); err != nil {
		return nil, fmt.Errorf("parse SKILL.md YAML frontmatter: %w", err)
	}
	fm.Name = strings.TrimSpace(fm.Name)
	fm.Description = strings.TrimSpace(fm.Description)
	fm.Version = strings.TrimSpace(fm.Version)
	return &fm, nil
}

// InspectDir validates a single skill directory, parses SKILL.md, and computes its deterministic TreeHash.
func InspectDir(dir string) (*LocalSkill, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	skillMD := filepath.Join(absDir, "SKILL.md")
	info, err := os.Stat(skillMD)
	if err != nil || info.IsDir() {
		return nil, fmt.Errorf("directory %q does not contain a SKILL.md file", absDir)
	}

	fm, err := ParseSkillMD(skillMD)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", skillMD, err)
	}

	name := fm.Name
	if name == "" {
		name = filepath.Base(absDir)
	}
	if err := ValidateName(name); err != nil {
		return nil, err
	}

	treeHash, count, totalBytes, err := ComputeTreeHash(absDir)
	if err != nil {
		return nil, fmt.Errorf("compute tree hash for %q: %w", absDir, err)
	}

	return &LocalSkill{
		Name:        name,
		Description: fm.Description,
		Version:     fm.Version,
		Dir:         absDir,
		TreeHash:    treeHash,
		FileCount:   count,
		TotalBytes:  totalBytes,
	}, nil
}

// Discover locates one or multiple skills starting at rootPath.
// Supported layouts:
// 1. Single skill folder: `<rootPath>/SKILL.md`
// 2. Repository layout: `<rootPath>/skills/<name>/SKILL.md`
// 3. Flat collection: `<rootPath>/<name>/SKILL.md`
func Discover(rootPath string, filterNames []string) ([]*LocalSkill, error) {
	absRoot, err := filepath.Abs(rootPath)
	if err != nil {
		return nil, err
	}
	stat, err := os.Stat(absRoot)
	if err != nil {
		return nil, err
	}
	if !stat.IsDir() {
		return nil, fmt.Errorf("%q is not a directory", absRoot)
	}

	var candidates []string
	if fileExists(filepath.Join(absRoot, "SKILL.md")) {
		candidates = append(candidates, absRoot)
	} else {
		// Check <rootPath>/skills/*
		skillsSub := filepath.Join(absRoot, "skills")
		if entries, err := os.ReadDir(skillsSub); err == nil {
			for _, e := range entries {
				p := filepath.Join(skillsSub, e.Name())
				if isDirOrSymlinkDir(p) && fileExists(filepath.Join(p, "SKILL.md")) {
					candidates = append(candidates, p)
				}
			}
		}
		// Check <rootPath>/*
		if entries, err := os.ReadDir(absRoot); err == nil {
			for _, e := range entries {
				if e.Name() == "skills" || shouldIgnoreName(e.Name()) {
					continue
				}
				p := filepath.Join(absRoot, e.Name())
				if isDirOrSymlinkDir(p) && fileExists(filepath.Join(p, "SKILL.md")) {
					candidates = append(candidates, p)
				}
			}
		}
	}

	if len(candidates) == 0 {
		return nil, errors.New("no skills (containing SKILL.md) found under " + absRoot)
	}

	filterSet := make(map[string]bool)
	for _, f := range filterNames {
		for _, part := range strings.Split(f, ",") {
			t := strings.TrimSpace(part)
			if t != "" {
				filterSet[t] = true
			}
		}
	}

	seen := make(map[string]string)
	var out []*LocalSkill
	for _, c := range candidates {
		sk, err := InspectDir(c)
		if err != nil {
			return nil, err
		}
		if len(filterSet) > 0 && !filterSet[sk.Name] && !filterSet[filepath.Base(c)] {
			continue
		}
		if prev, dup := seen[sk.Name]; dup {
			return nil, fmt.Errorf("duplicate skill name %q found in %q and %q", sk.Name, prev, c)
		}
		seen[sk.Name] = c
		out = append(out, sk)
	}

	if len(filterSet) > 0 && len(out) == 0 {
		return nil, fmt.Errorf("no matching skills found for filter %v", filterNames)
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func isDirOrSymlinkDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func shouldIgnoreName(name string) bool {
	switch name {
	case ".git", ".svn", ".hg", ".DS_Store", "node_modules", "__pycache__", ".venv", "venv", ".pytest_cache", ".mypy_cache":
		return true
	}
	if strings.HasPrefix(name, ".skillctl-") || strings.HasPrefix(name, ".put-") {
		return true
	}
	if strings.HasSuffix(name, ".pyc") || strings.HasSuffix(name, ".pyo") {
		return true
	}
	return false
}

// WalkSkillFiles returns sorted relative file paths within skillDir, skipping ignored artifacts.
func WalkSkillFiles(skillDir string) ([]string, error) {
	var relPaths []string
	err := filepath.WalkDir(skillDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == skillDir {
			return nil
		}
		if shouldIgnoreName(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			// Skip symlinks inside skill packages for portable cross-platform extraction safety.
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(skillDir, path)
		if err != nil {
			return err
		}
		relPaths = append(relPaths, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(relPaths)
	return relPaths, nil
}
