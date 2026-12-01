package cli

import (
	"fmt"
	"os"
	"sort"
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
		Short:   "Search and list skills across local AI coding agents as grouped tables",
		Example: `  # List all skills grouped into separate tables per Agent source
  skillctl search

  # Filter by keyword across skill names and descriptions
  skillctl search android

  # Inspect skills installed under specific agents only
  skillctl search -a antigravity,claude,pi,codex,dsh`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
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

			out := cmd.OutOrStdout()
			if len(items) == 0 {
				if query != "" {
					fmt.Fprintf(out, "No local agent skills matching %q found.\n", query)
				} else {
					fmt.Fprintln(out, "No skills found in any scanned local agent directories.")
				}
				return nil
			}

			type groupKey struct {
				agentID   string
				agentName string
				scope     string
				dir       string
			}
			var order []groupKey
			grouped := make(map[groupKey][]skill.AgentSkillEntry)
			uniqueSnapshots := make(map[string]bool)
			totalValid := 0
			totalInvalid := 0

			for _, it := range items {
				gk := groupKey{
					agentID:   it.AgentID,
					agentName: it.AgentName,
					scope:     it.Scope,
					dir:       it.AgentDir,
				}
				if _, exists := grouped[gk]; !exists {
					order = append(order, gk)
				}
				grouped[gk] = append(grouped[gk], it)
				if it.Valid && it.Skill != nil {
					totalValid++
					uniqueSnapshots[it.Skill.Name+"\x00"+it.Skill.TreeHash] = true
				} else {
					totalInvalid++
				}
			}

			maxWidth := detectTableMaxWidth()
			headers := []string{"SKILL", "STATUS", "HASH", "DESCRIPTION / DETAILS"}

			type preparedTable struct {
				gk       groupKey
				gValid   int
				gInvalid int
				rows     [][]string
			}
			tables := make([]preparedTable, 0, len(order))
			allTableRows := make([][][]string, 0, len(order))

			for _, gk := range order {
				groupItems := grouped[gk]
				sort.Slice(groupItems, func(i, j int) bool {
					return groupItems[i].EntryName < groupItems[j].EntryName
				})

				gValid := 0
				gInvalid := 0
				rows := make([][]string, 0, len(groupItems))
				for _, entry := range groupItems {
					if !entry.Valid {
						gInvalid++
						rows = append(rows, []string{
							entry.EntryName,
							"INVALID",
							"-",
							compactInvalidReason(entry.InvalidErr),
						})
						continue
					}
					gValid++
					sk := entry.Skill
					status := "valid"
					detail := sk.Description
					if entry.IsSymlink {
						status = "symlink"
						if entry.RealPath != "" {
							detail = fmt.Sprintf("(-> %s) %s", shortenHome(entry.RealPath, home), sk.Description)
						}
					}
					rows = append(rows, []string{
						sk.Name,
						status,
						shortHash(sk.TreeHash),
						detail,
					})
				}
				tables = append(tables, preparedTable{
					gk:       gk,
					gValid:   gValid,
					gInvalid: gInvalid,
					rows:     rows,
				})
				allTableRows = append(allTableRows, rows)
			}

			colWidths := computeTableWidths(headers, allTableRows, maxWidth)

			for idx, tbl := range tables {
				if idx > 0 {
					fmt.Fprintln(out)
				}
				countBadge := fmt.Sprintf("%d valid", tbl.gValid)
				if tbl.gInvalid > 0 {
					countBadge = fmt.Sprintf("%d valid, %d invalid", tbl.gValid, tbl.gInvalid)
				}
				fmt.Fprintf(out, "● %s [%s] — %s (%s)\n",
					tbl.gk.agentID, tbl.gk.scope, shortenHome(tbl.gk.dir, home), countBadge)
				renderBoxTableWithWidths(out, headers, tbl.rows, colWidths)
			}

			fmt.Fprintf(out, "\nTotal: %d valid (%d unique), %d invalid across %d source(s).\n",
				totalValid, len(uniqueSnapshots), totalInvalid, len(order))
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

func compactInvalidReason(msg string) string {
	switch {
	case strings.Contains(msg, "not a single skill (missing root SKILL.md"):
		if lp := strings.Index(msg, "(missing root SKILL.md"); lp >= 0 {
			inner := strings.TrimSuffix(msg[lp+1:], ")")
			if semi := strings.Index(inner, ";"); semi >= 0 {
				inner = inner[:semi]
			}
			return inner
		}
		return "missing root SKILL.md (collection folder)"
	case strings.Contains(msg, "missing required SKILL.md"):
		return "missing required SKILL.md"
	default:
		return conciseReason(msg)
	}
}
