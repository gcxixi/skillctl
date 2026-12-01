package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/gcxixi/skillctl/internal/agent"
	"github.com/gcxixi/skillctl/internal/skill"
)

func newSearchCmd() *cobra.Command {
	var (
		agents      []string
		globalOnly  bool
		projectOnly bool
		validOnly   bool
	)

	cmd := &cobra.Command{
		Use:     "search [query]",
		Aliases: []string{"scan", "find", "discover"},
		Short:   "Search and audit skills across all AI coding agents on this machine",
		Example: `  # Scan all global & current-project agent skill directories on this machine
  skillctl search

  # Filter by keyword across skill names and descriptions
  skillctl search android

  # Inspect skills installed under specific agents only
  skillctl search -a antigravity,claude,pi,codex,dsh`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			query := ""
			if len(args) > 0 {
				query = args[0]
			}

			var specs []agent.Spec
			if len(agents) > 0 {
				var err error
				specs, err = agent.Resolve(agents)
				if err != nil {
					return err
				}
			}

			includeGlobal := true
			includeProj := true
			if globalOnly && !projectOnly {
				includeProj = false
			} else if projectOnly && !globalOnly {
				includeGlobal = false
			}

			home, _ := os.UserHomeDir()
			cwd, _ := os.Getwd()

			items, err := skill.ScanAgentSkills(skill.ScanOptions{
				Agents:        specs,
				IncludeGlobal: includeGlobal,
				IncludeProj:   includeProj,
				HomeDir:       home,
				ProjectDir:    cwd,
				Query:         query,
				ValidOnly:     validOnly,
			})
			if err != nil {
				return err
			}

			if len(items) == 0 {
				if query != "" {
					fmt.Printf("No local agent skills matching %q found.\n", query)
				} else {
					fmt.Println("No skills found in any scanned local agent directories.")
				}
				return nil
			}

			type groupKey struct {
				agentID string
				scope   string
				dir     string
			}
			var order []groupKey
			grouped := make(map[groupKey][]skill.AgentSkillEntry)
			uniqueHashes := make(map[string]string)
			validCount := 0
			invalidCount := 0

			for _, it := range items {
				gk := groupKey{agentID: it.AgentID, scope: it.Scope, dir: it.AgentDir}
				if _, exists := grouped[gk]; !exists {
					order = append(order, gk)
				}
				grouped[gk] = append(grouped[gk], it)
				if it.Valid && it.Skill != nil {
					validCount++
					uniqueHashes[it.Skill.Name+"\x00"+it.Skill.TreeHash] = it.Skill.Name
				} else {
					invalidCount++
				}
			}

			for i, gk := range order {
				if i > 0 {
					fmt.Println()
				}
				fmt.Printf("[%s] (%s) %s\n", gk.agentID, gk.scope, gk.dir)
				for _, entry := range grouped[gk] {
					if !entry.Valid {
						fmt.Printf("  ✗ %-26s [INVALID] %s\n", entry.EntryName, conciseReason(entry.InvalidErr))
						continue
					}
					sk := entry.Skill
					linkNote := ""
					if entry.IsSymlink && entry.RealPath != "" {
						linkNote = " -> " + entry.RealPath
					}
					desc := sk.Description
					if len(desc) > 64 {
						desc = desc[:61] + "..."
					}
					fmt.Printf("  ✓ %-26s (%s)%s\n", sk.Name, shortHash(sk.TreeHash), linkNote)
					if desc != "" {
						fmt.Printf("      %s\n", desc)
					}
				}
			}

			fmt.Printf("\nSummary: %d valid entry/entries (%d unique skill snapshot(s))", validCount, len(uniqueHashes))
			if invalidCount > 0 {
				fmt.Printf(", %d invalid directory/directories", invalidCount)
			}
			fmt.Printf(" across %d agent directory/directories.\n", len(order))
			return nil
		},
	}

	cmd.Flags().StringSliceVarP(&agents, "agent", "a", nil, "Filter by specific agent(s) (e.g. claude, codex, antigravity, pi, dsh)")
	cmd.Flags().BoolVarP(&globalOnly, "global", "g", false, "Scan only global ($HOME) agent directories")
	cmd.Flags().BoolVar(&projectOnly, "project", false, "Scan only current project working directory")
	cmd.Flags().BoolVar(&validOnly, "valid-only", false, "Hide directories that fail SKILL.md integrity checks")
	return cmd
}

func conciseReason(msg string) string {
	if idx := strings.Index(msg, ": "); idx >= 0 && idx+2 < len(msg) {
		return msg[idx+2:]
	}
	return msg
}
