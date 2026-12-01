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

	"github.com/gcxixi/skillctl/internal/agent"
)

var validSkillNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

// Frontmatter represents YAML metadata parsed from the top of SKILL.md.
type Frontmatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

// LocalSkill describes a validated skill directory discovered on the local filesystem.
type LocalSkill struct {
	Name        string
	Description string
	Dir         string // Resolved real directory path (symlinks evaluated)
	SourcePath  string // Original path before symlink resolution
	TreeHash    string
	FileCount   int
	TotalBytes  int64
}

// ExpandPath expands a leading `~` or `~/` to the current user's home directory and returns an absolute path.
func ExpandPath(p string) (string, error) {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		trimmed = "."
	}
	if trimmed == "~" || strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home directory: %w", err)
		}
		if trimmed == "~" {
			trimmed = home
		} else {
			trimmed = filepath.Join(home, trimmed[2:])
		}
	}
	return filepath.Abs(trimmed)
}

// ValidateName checks that a skill name is safe for filesystem paths and object keys.
func ValidateName(name string) error {
	if !validSkillNameRe.MatchString(name) || strings.Contains(name, "..") {
		return fmt.Errorf("invalid skill name %q: must match [a-zA-Z0-9._-] and start with alphanumeric", name)
	}
	return nil
}

// ParseSkillMDStrict reads SKILL.md and strictly validates YAML frontmatter (`name` and `description` required).
func ParseSkillMDStrict(skillMDPath string) (*Frontmatter, error) {
	data, err := os.ReadFile(skillMDPath)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("SKILL.md is empty")
	}
	fm, hasFM, err := parseFrontmatter(data)
	if err != nil {
		return nil, err
	}
	if !hasFM {
		return nil, errors.New("SKILL.md is missing required YAML frontmatter (`---` header with `name` and `description`)")
	}
	if fm.Name == "" {
		return nil, errors.New("SKILL.md frontmatter is missing required `name` field")
	}
	if err := ValidateName(fm.Name); err != nil {
		return nil, err
	}
	if fm.Description == "" {
		return nil, errors.New("SKILL.md frontmatter is missing required `description` field")
	}
	return fm, nil
}

// ParseFrontmatterBytes extracts YAML frontmatter delimited by `---` lines.
func ParseFrontmatterBytes(data []byte) (*Frontmatter, error) {
	fm, _, err := parseFrontmatter(data)
	return fm, err
}

func parseFrontmatter(data []byte) (*Frontmatter, bool, error) {
	normalized := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	if !bytes.HasPrefix(normalized, []byte("---\n")) {
		return &Frontmatter{}, false, nil
	}
	rest := normalized[4:]
	endIdx := bytes.Index(rest, []byte("\n---\n"))
	if endIdx < 0 {
		if bytes.HasSuffix(rest, []byte("\n---")) {
			endIdx = len(rest) - 4
		} else {
			return nil, false, errors.New("unclosed YAML frontmatter delimiter `---` in SKILL.md")
		}
	}
	var fm Frontmatter
	if err := yaml.Unmarshal(rest[:endIdx], &fm); err != nil {
		return nil, true, fmt.Errorf("invalid YAML frontmatter in SKILL.md: %w", err)
	}
	fm.Name = strings.TrimSpace(fm.Name)
	fm.Description = strings.TrimSpace(fm.Description)
	return &fm, true, nil
}

// InspectDir strictly validates that `dir` is a complete, usable single skill directory:
// 1. Resolves directory symlinks (rejects broken symlinks or non-directories)
// 2. Requires exact case-sensitive `SKILL.md` regular file at root
// 3. Validates YAML frontmatter (`name` + `description`)
// 4. Rejects broken symlinks inside the skill tree and computes deterministic TreeHash
func InspectDir(dir string) (*LocalSkill, error) {
	absSource, err := ExpandPath(dir)
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(absSource); err != nil {
		return nil, fmt.Errorf("skill path %q does not exist: %w", absSource, err)
	}

	realDir, err := filepath.EvalSymlinks(absSource)
	if err != nil {
		return nil, fmt.Errorf("broken symlink or inaccessible skill path %q: %w", absSource, err)
	}
	stat, err := os.Stat(realDir)
	if err != nil {
		return nil, fmt.Errorf("cannot stat skill directory %q: %w", realDir, err)
	}
	if !stat.IsDir() {
		return nil, fmt.Errorf("path %q is a file, expected a skill directory containing SKILL.md", absSource)
	}

	if err := checkExactRootSkillMD(realDir, absSource); err != nil {
		return nil, err
	}

	skillMDPath := filepath.Join(realDir, "SKILL.md")
	fm, err := ParseSkillMDStrict(skillMDPath)
	if err != nil {
		return nil, fmt.Errorf("invalid skill in %q: %w", absSource, err)
	}

	treeHash, count, totalBytes, err := ComputeTreeHash(realDir)
	if err != nil {
		return nil, fmt.Errorf("invalid skill tree in %q: %w", absSource, err)
	}
	if count == 0 || totalBytes == 0 {
		return nil, fmt.Errorf("skill directory %q contains no valid files", absSource)
	}

	return &LocalSkill{
		Name:        fm.Name,
		Description: fm.Description,
		Dir:         realDir,
		SourcePath:  absSource,
		TreeHash:    treeHash,
		FileCount:   count,
		TotalBytes:  totalBytes,
	}, nil
}

func checkExactRootSkillMD(realDir string, displayDir string) error {
	entries, err := os.ReadDir(realDir)
	if err != nil {
		return fmt.Errorf("read directory %q: %w", displayDir, err)
	}

	var wrongCaseName string
	hasExact := false
	for _, e := range entries {
		if e.Name() == "SKILL.md" {
			info, err := e.Info()
			if err != nil {
				return fmt.Errorf("stat SKILL.md in %q: %w", displayDir, err)
			}
			if info.IsDir() {
				return fmt.Errorf("invalid skill %q: SKILL.md is a directory, must be a regular file", displayDir)
			}
			hasExact = true
			break
		}
		if strings.EqualFold(e.Name(), "SKILL.md") {
			wrongCaseName = e.Name()
		}
	}

	if hasExact {
		return nil
	}
	if wrongCaseName != "" {
		return fmt.Errorf("invalid skill directory %q: found %q, filename must be uppercase \"SKILL.md\" for cross-platform compatibility", displayDir, wrongCaseName)
	}

	// Check if subdirectories contain skills to give an actionable error message
	subCount := countSubSkills(realDir)
	if subCount > 0 {
		return fmt.Errorf("directory %q is not a single skill (missing root SKILL.md, but found %d sub-skill(s) underneath; specify a single skill subdirectory or pass --all / --skill <name>)", displayDir, subCount)
	}
	return fmt.Errorf("invalid skill directory %q: missing required SKILL.md", displayDir)
}

func countSubSkills(dir string) int {
	count := 0
	for _, sub := range []string{filepath.Join(dir, "skills"), dir} {
		entries, err := os.ReadDir(sub)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if shouldIgnoreName(e.Name()) || (sub == dir && e.Name() == "skills") {
				continue
			}
			p := filepath.Join(sub, e.Name())
			if isDirOrSymlinkDir(p) && hasExactFile(p, "SKILL.md") {
				count++
			}
		}
	}
	return count
}

func hasExactFile(dir, want string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Name() == want && !e.IsDir() {
			return true
		}
	}
	return false
}

// DiscoverCollection locates multiple skills inside a repository/collection directory (`<root>/skills/*` or `<root>/*`),
// or a single skill if `rootPath` itself has `SKILL.md`. Every returned skill passes strict integrity validation.
func DiscoverCollection(rootPath string, filterNames []string) ([]*LocalSkill, error) {
	absRoot, err := ExpandPath(rootPath)
	if err != nil {
		return nil, err
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, fmt.Errorf("cannot access path %q: %w", absRoot, err)
	}
	stat, err := os.Stat(realRoot)
	if err != nil {
		return nil, err
	}
	if !stat.IsDir() {
		return nil, fmt.Errorf("%q is not a directory", absRoot)
	}

	filterSet := normalizeFilterSet(filterNames)

	// If root itself is a single skill directory, validate it directly.
	if hasExactFile(realRoot, "SKILL.md") {
		sk, err := InspectDir(absRoot)
		if err != nil {
			return nil, err
		}
		if len(filterSet) > 0 && !filterSet[sk.Name] && !filterSet[filepath.Base(absRoot)] {
			return nil, fmt.Errorf("skill %q at %q does not match filter %v", sk.Name, absRoot, filterNames)
		}
		return []*LocalSkill{sk}, nil
	}

	var candidates []string
	skillsSub := filepath.Join(realRoot, "skills")
	if entries, err := os.ReadDir(skillsSub); err == nil {
		for _, e := range entries {
			if shouldIgnoreName(e.Name()) {
				continue
			}
			p := filepath.Join(skillsSub, e.Name())
			if isDirOrSymlinkDir(p) && hasExactFile(p, "SKILL.md") {
				candidates = append(candidates, p)
			}
		}
	}
	if entries, err := os.ReadDir(realRoot); err == nil {
		for _, e := range entries {
			if e.Name() == "skills" || shouldIgnoreName(e.Name()) {
				continue
			}
			p := filepath.Join(realRoot, e.Name())
			if isDirOrSymlinkDir(p) && hasExactFile(p, "SKILL.md") {
				candidates = append(candidates, p)
			}
		}
	}

	if len(candidates) == 0 {
		return nil, fmt.Errorf("no valid skills (containing SKILL.md) found under %q", absRoot)
	}

	seen := make(map[string]string)
	var out []*LocalSkill
	for _, c := range candidates {
		baseName := filepath.Base(c)
		// If filtering by specific names, skip unrelated directories before failing on unrelated broken folders
		if len(filterSet) > 0 && !filterSet[baseName] {
			// Peek frontmatter name in case folder name differs from SKILL.md `name`
			if fm, fmErr := ParseSkillMDStrict(filepath.Join(c, "SKILL.md")); fmErr != nil || !filterSet[fm.Name] {
				continue
			}
		}
		sk, err := InspectDir(c)
		if err != nil {
			return nil, err
		}
		if len(filterSet) > 0 && !filterSet[sk.Name] && !filterSet[baseName] {
			continue
		}
		if prev, dup := seen[sk.Name]; dup {
			return nil, fmt.Errorf("duplicate skill name %q found in %q and %q", sk.Name, prev, c)
		}
		seen[sk.Name] = c
		out = append(out, sk)
	}

	if len(filterSet) > 0 {
		// Ensure every explicitly requested skill name was actually found
		foundNames := make(map[string]bool)
		for _, sk := range out {
			foundNames[sk.Name] = true
			foundNames[filepath.Base(sk.SourcePath)] = true
		}
		for req := range filterSet {
			if !foundNames[req] {
				return nil, fmt.Errorf("skill %q not found or invalid under %q", req, absRoot)
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// Discover preserves backward compatibility with DiscoverCollection.
func Discover(rootPath string, filterNames []string) ([]*LocalSkill, error) {
	return DiscoverCollection(rootPath, filterNames)
}

// AgentSkillEntry describes a directory entry discovered inside a local Agent's skills directory.
type AgentSkillEntry struct {
	AgentID    string
	AgentName  string
	Scope      string // "global" | "project"
	AgentDir   string
	EntryName  string
	EntryPath  string
	RealPath   string
	IsSymlink  bool
	Valid      bool
	InvalidErr string
	Skill      *LocalSkill
}

// ScanOptions configures local machine agent skill discovery.
type ScanOptions struct {
	Agents        []agent.Spec // Nil means all BuiltinSpecs
	IncludeGlobal bool
	IncludeProj   bool
	HomeDir       string
	ProjectDir    string
	Query         string
	ValidOnly     bool
}

// ScanAgentSkills discovers skills installed across local AI coding agents (Claude, Codex, Antigravity, Pi, DSH, etc.).
func ScanAgentSkills(opts ScanOptions) ([]AgentSkillEntry, error) {
	specs := opts.Agents
	if len(specs) == 0 {
		specs = agent.BuiltinSpecs
	}
	query := strings.ToLower(strings.TrimSpace(opts.Query))

	absHome := ""
	if opts.HomeDir != "" {
		absHome, _ = filepath.Abs(opts.HomeDir)
	}
	absProj := ""
	if opts.ProjectDir != "" {
		absProj, _ = filepath.Abs(opts.ProjectDir)
	}

	type scanTarget struct {
		spec  agent.Spec
		scope string
		dir   string
	}
	var targets []scanTarget
	seenScopeDir := make(map[string]bool)

	addTargets := func(scope, base string) {
		if base == "" {
			return
		}
		for _, sp := range specs {
			d := sp.TargetDir(scope == "global", base)
			key := sp.ID + "\x00" + scope + "\x00" + d
			if seenScopeDir[key] {
				continue
			}
			seenScopeDir[key] = true
			targets = append(targets, scanTarget{spec: sp, scope: scope, dir: d})
		}
	}

	if opts.IncludeGlobal {
		addTargets("global", absHome)
	}
	if opts.IncludeProj && absProj != "" && absProj != absHome {
		addTargets("project", absProj)
	}

	var results []AgentSkillEntry
	for _, t := range targets {
		entries, err := os.ReadDir(t.dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			entryPath := filepath.Join(t.dir, e.Name())
			lstat, err := os.Lstat(entryPath)
			if err != nil {
				continue
			}
			isLink := lstat.Mode()&os.ModeSymlink != 0
			if !lstat.IsDir() && !isLink {
				continue
			}

			item := AgentSkillEntry{
				AgentID:   t.spec.ID,
				AgentName: t.spec.DisplayName,
				Scope:     t.scope,
				AgentDir:  t.dir,
				EntryName: e.Name(),
				EntryPath: entryPath,
				IsSymlink: isLink,
			}

			if realP, evalErr := filepath.EvalSymlinks(entryPath); evalErr == nil {
				item.RealPath = realP
			}

			sk, err := InspectDir(entryPath)
			if err != nil {
				if opts.ValidOnly {
					continue
				}
				item.Valid = false
				item.InvalidErr = err.Error()
			} else {
				item.Valid = true
				item.Skill = sk
			}

			if query != "" && !matchesQuery(item, query) {
				continue
			}
			results = append(results, item)
		}
	}
	return results, nil
}

// ResolveFromAgent locates and strictly validates specific skill(s) (or all valid skills) under a given Agent.
func ResolveFromAgent(spec agent.Spec, global bool, baseDir string, skillNames []string, all bool) ([]*LocalSkill, error) {
	agentDir := spec.TargetDir(global, baseDir)
	info, err := os.Stat(agentDir)
	if err != nil || !info.IsDir() {
		scope := "project"
		if global {
			scope = "global"
		}
		return nil, fmt.Errorf("agent %q (%s) skills directory does not exist: %s", spec.ID, scope, agentDir)
	}

	entries, err := os.ReadDir(agentDir)
	if err != nil {
		return nil, fmt.Errorf("read agent %q skills directory %q: %w", spec.ID, agentDir, err)
	}

	if all {
		var out []*LocalSkill
		seen := make(map[string]bool)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			p := filepath.Join(agentDir, e.Name())
			if !isDirOrSymlinkDir(p) {
				continue
			}
			sk, err := InspectDir(p)
			if err != nil {
				// Skip non-skill folders during `--all` scan on an agent dir, or warn caller?
				// Returning only valid skills while caller can see invalid ones via `search`,
				// UNLESS zero valid skills exist.
				continue
			}
			if !seen[sk.Name] {
				seen[sk.Name] = true
				out = append(out, sk)
			}
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("no valid skills found under agent %q (%s)", spec.ID, agentDir)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		return out, nil
	}

	requested := normalizeSlice(skillNames)
	if len(requested) == 0 {
		return nil, fmt.Errorf("specify `--skill <name>` (or `--all`) when uploading from agent %q", spec.ID)
	}

	var out []*LocalSkill
	seen := make(map[string]bool)
	for _, req := range requested {
		// 1. Direct match on `<agentDir>/<req>`
		directPath := filepath.Join(agentDir, req)
		if _, lerr := os.Lstat(directPath); lerr == nil {
			sk, err := InspectDir(directPath)
			if err != nil {
				return nil, fmt.Errorf("agent %q skill %q failed integrity check: %w", spec.ID, req, err)
			}
			if !seen[sk.Name] {
				seen[sk.Name] = true
				out = append(out, sk)
			}
			continue
		}

		// 2. Fallback: match against `SKILL.md` frontmatter `name` in case folder name differs
		var matched *LocalSkill
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			p := filepath.Join(agentDir, e.Name())
			sk, err := InspectDir(p)
			if err == nil && sk.Name == req {
				matched = sk
				break
			}
		}
		if matched == nil {
			return nil, fmt.Errorf("skill %q not found under agent %q (%s)", req, spec.ID, agentDir)
		}
		if !seen[matched.Name] {
			seen[matched.Name] = true
			out = append(out, matched)
		}
	}
	return out, nil
}

func matchesQuery(item AgentSkillEntry, q string) bool {
	if strings.Contains(strings.ToLower(item.EntryName), q) ||
		strings.Contains(strings.ToLower(item.AgentID), q) {
		return true
	}
	if item.Skill != nil {
		if strings.Contains(strings.ToLower(item.Skill.Name), q) ||
			strings.Contains(strings.ToLower(item.Skill.Description), q) {
			return true
		}
	}
	return false
}

func normalizeFilterSet(names []string) map[string]bool {
	set := make(map[string]bool)
	for _, n := range normalizeSlice(names) {
		set[n] = true
	}
	return set
}

func normalizeSlice(raw []string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, item := range raw {
		for _, part := range strings.Split(item, ",") {
			t := strings.TrimSpace(part)
			if t != "" && !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	return out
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

// WalkSkillFiles returns sorted relative file paths within skillDir, skipping ignored artifacts
// and rejecting broken symlinks so corrupt skill trees are caught before upload.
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
			// Verify symlink is not broken; if it points to a regular file inside/outside, dereference safely during pack
			targetInfo, err := os.Stat(path)
			if err != nil {
				return fmt.Errorf("broken symlink detected at %q: %w", path, err)
			}
			if targetInfo.Mode().IsRegular() {
				rel, err := filepath.Rel(skillDir, path)
				if err != nil {
					return err
				}
				relPaths = append(relPaths, filepath.ToSlash(rel))
			}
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
