package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Spec defines skill directory conventions for a supported AI coding agent.
type Spec struct {
	ID            string
	DisplayName   string
	Aliases       []string
	GlobalRelDir  string // Relative to user home directory
	ProjectRelDir string // Relative to project working directory
	DetectRelDirs []string
}

// BuiltinSpecs lists first-class supported coding agents (ordered by priority/popularity).
var BuiltinSpecs = []Spec{
	{
		ID:            "claude-code",
		DisplayName:   "Claude Code",
		Aliases:       []string{"claude", "claude-code"},
		GlobalRelDir:  ".claude/skills",
		ProjectRelDir: ".claude/skills",
		DetectRelDirs: []string{".claude"},
	},
	{
		ID:            "codex",
		DisplayName:   "OpenAI Codex",
		Aliases:       []string{"codex", "openai-codex"},
		GlobalRelDir:  ".codex/skills",
		ProjectRelDir: ".codex/skills",
		DetectRelDirs: []string{".codex"},
	},
	{
		ID:            "antigravity",
		DisplayName:   "Antigravity",
		Aliases:       []string{"antigravity", "agy", "antigravity-cli"},
		GlobalRelDir:  ".gemini/config/skills",
		ProjectRelDir: ".agent/skills",
		DetectRelDirs: []string{".gemini/config", ".gemini/antigravity", ".gemini/antigravity-cli"},
	},
	{
		ID:            "pi",
		DisplayName:   "Pi Coding Agent",
		Aliases:       []string{"pi", "pi-coding-agent"},
		GlobalRelDir:  ".pi/agent/skills",
		ProjectRelDir: ".pi/skills",
		DetectRelDirs: []string{".pi/agent", ".pi"},
	},
	{
		ID:            "dsh",
		DisplayName:   "DSH (DeepSeek Harness)",
		Aliases:       []string{"dsh", "deepseek-harness"},
		GlobalRelDir:  ".dsh/skills",
		ProjectRelDir: ".dsh/skills",
		DetectRelDirs: []string{".dsh", ".config/dsh"},
	},
	{
		ID:            "cursor",
		DisplayName:   "Cursor",
		Aliases:       []string{"cursor"},
		GlobalRelDir:  ".cursor/skills",
		ProjectRelDir: ".cursor/skills",
		DetectRelDirs: []string{".cursor"},
	},
	{
		ID:            "gemini-cli",
		DisplayName:   "Gemini CLI",
		Aliases:       []string{"gemini", "gemini-cli"},
		GlobalRelDir:  ".gemini/skills",
		ProjectRelDir: ".gemini/skills",
		DetectRelDirs: []string{".gemini"},
	},
	{
		ID:            "opencode",
		DisplayName:   "OpenCode",
		Aliases:       []string{"opencode"},
		GlobalRelDir:  ".config/opencode/skills",
		ProjectRelDir: ".opencode/skills",
		DetectRelDirs: []string{".config/opencode"},
	},
	{
		ID:            "windsurf",
		DisplayName:   "Windsurf",
		Aliases:       []string{"windsurf", "codeium"},
		GlobalRelDir:  ".codeium/windsurf/skills",
		ProjectRelDir: ".windsurf/skills",
		DetectRelDirs: []string{".codeium/windsurf"},
	},
	{
		ID:            "cline",
		DisplayName:   "Cline",
		Aliases:       []string{"cline"},
		GlobalRelDir:  ".cline/skills",
		ProjectRelDir: ".cline/skills",
		DetectRelDirs: []string{".cline"},
	},
	{
		ID:            "roo",
		DisplayName:   "Roo Code",
		Aliases:       []string{"roo", "roo-code"},
		GlobalRelDir:  ".roo/skills",
		ProjectRelDir: ".roo/skills",
		DetectRelDirs: []string{".roo"},
	},
	{
		ID:            "github-copilot",
		DisplayName:   "GitHub Copilot",
		Aliases:       []string{"copilot", "github-copilot"},
		GlobalRelDir:  ".copilot/skills",
		ProjectRelDir: ".github/skills",
		DetectRelDirs: []string{".copilot"},
	},
	{
		ID:            "amp",
		DisplayName:   "Amp",
		Aliases:       []string{"amp"},
		GlobalRelDir:  ".config/agents/skills",
		ProjectRelDir: ".agents/skills",
		DetectRelDirs: []string{".config/agents"},
	},
	{
		ID:            "kimi",
		DisplayName:   "Kimi Code CLI",
		Aliases:       []string{"kimi", "kimi-code-cli"},
		GlobalRelDir:  ".kimi/skills",
		ProjectRelDir: ".kimi/skills",
		DetectRelDirs: []string{".kimi"},
	},
	{
		ID:            "universal",
		DisplayName:   "Universal (.agents/skills)",
		Aliases:       []string{"universal", "agents"},
		GlobalRelDir:  ".agents/skills",
		ProjectRelDir: ".agents/skills",
		DetectRelDirs: []string{".agents"},
	},
}

// CanonicalSkillsDir returns the single-source-of-truth `.agents/skills` directory.
func CanonicalSkillsDir(baseDir string) string {
	return filepath.Join(baseDir, ".agents", "skills")
}

// TargetDir returns the skills directory for a given Spec under global (homeDir) or project (projectDir) scope.
func (s Spec) TargetDir(global bool, baseDir string) string {
	if global {
		return filepath.Join(baseDir, filepath.FromSlash(s.GlobalRelDir))
	}
	return filepath.Join(baseDir, filepath.FromSlash(s.ProjectRelDir))
}

// IsDetected reports whether the agent's host configuration folder exists under homeDir.
func (s Spec) IsDetected(homeDir string) bool {
	if homeDir == "" {
		return false
	}
	for _, rel := range s.DetectRelDirs {
		if info, err := os.Stat(filepath.Join(homeDir, filepath.FromSlash(rel))); err == nil && info.IsDir() {
			return true
		}
	}
	return false
}

// Resolve parses user-supplied agent names/aliases (supports comma-separated values or "all").
func Resolve(inputs []string) ([]Spec, error) {
	var tokens []string
	for _, raw := range inputs {
		for _, part := range strings.Split(raw, ",") {
			t := strings.ToLower(strings.TrimSpace(part))
			if t != "" {
				tokens = append(tokens, t)
			}
		}
	}
	if len(tokens) == 0 {
		return nil, nil
	}

	for _, t := range tokens {
		if t == "all" {
			out := make([]Spec, 0, len(BuiltinSpecs))
			for _, s := range BuiltinSpecs {
				if s.ID != "universal" {
					out = append(out, s)
				}
			}
			return out, nil
		}
	}

	index := make(map[string]Spec)
	for _, s := range BuiltinSpecs {
		index[strings.ToLower(s.ID)] = s
		for _, alias := range s.Aliases {
			index[strings.ToLower(alias)] = s
		}
	}

	seen := make(map[string]bool)
	var resolved []Spec
	for _, t := range tokens {
		spec, ok := index[t]
		if !ok {
			return nil, fmt.Errorf("unknown agent %q (supported: %s)", t, SupportedIDsSummary())
		}
		if !seen[spec.ID] {
			seen[spec.ID] = true
			resolved = append(resolved, spec)
		}
	}
	return resolved, nil
}

// DetectInstalled returns all non-universal agents detected under homeDir.
func DetectInstalled(homeDir string) []Spec {
	var out []Spec
	for _, s := range BuiltinSpecs {
		if s.ID == "universal" {
			continue
		}
		if s.IsDetected(homeDir) {
			out = append(out, s)
		}
	}
	return out
}

// SupportedIDsSummary returns a sorted comma-separated list of primary agent IDs.
func SupportedIDsSummary() string {
	ids := make([]string, 0, len(BuiltinSpecs))
	for _, s := range BuiltinSpecs {
		ids = append(ids, s.ID)
	}
	sort.Strings(ids)
	return strings.Join(ids, ", ")
}
