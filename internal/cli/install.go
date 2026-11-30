package cli

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/gcxixi/skillctl/internal/syncer"
)

func newInstallCmd(rootOpts *rootOptions) *cobra.Command {
	var (
		global     bool
		agents     []string
		skillFlags []string
		installAll bool
		listOnly   bool
		copyMode   bool
		yes        bool
	)

	cmd := &cobra.Command{
		Use:     "install [skill[@version]...]",
		Aliases: []string{"add", "i"},
		Short:   "Install skill(s) from R2/OSS into popular AI coding agents",
		Example: `  # Install globally for Claude, Codex, Antigravity, Pi, and DSH
  skillctl install bark-notify x-to-md -g -a claude,codex,antigravity,pi,dsh

  # Install all remote skills globally (Vercel skills style)
  skillctl add --all -g -y

  # List available remote skills without installing
  skillctl install --list`,
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, cfg, err := rootOpts.initSyncService(cmd.Context())
			if err != nil {
				return err
			}

			if listOnly {
				return printRemoteSkills(cmd, svc)
			}

			var targets []string
			targets = append(targets, args...)
			targets = append(targets, skillFlags...)

			if installAll {
				idx, err := svc.GetIndex(cmd.Context())
				if err != nil {
					return err
				}
				if len(idx.Skills) == 0 {
					fmt.Println("No skills found in remote registry.")
					return nil
				}
				targets = targets[:0]
				for name := range idx.Skills {
					targets = append(targets, name)
				}
				sort.Strings(targets)
			}

			if len(targets) == 0 {
				return errors.New("specify at least one skill name (e.g. `skillctl install my-skill -g`), `--all`, or `--list`")
			}

			targetAgents, err := resolveTargetAgents(agents, cfg)
			if err != nil {
				return err
			}
			baseDir, err := resolveBaseDir(global)
			if err != nil {
				return err
			}

			mode := "symlink"
			if cfg != nil && strings.EqualFold(cfg.InstallMode, "copy") {
				mode = "copy"
			}
			if copyMode {
				mode = "copy"
			}

			_ = yes // Non-interactive clean execution supported out-of-the-box for scripts/CI

			var agentNames []string
			for _, sp := range targetAgents {
				agentNames = append(agentNames, sp.ID)
			}

			for _, ref := range targets {
				res, err := svc.Install(cmd.Context(), ref, syncer.InstallOptions{
					Global:      global,
					BaseDir:     baseDir,
					Agents:      targetAgents,
					InstallMode: mode,
				})
				if err != nil {
					return err
				}
				fmt.Printf("✓ installed %s@%s (%s)\n", res.Name, res.Version, res.TreeHash[:12])
				fmt.Printf("  canonical: %s\n", res.CanonicalDir)
				if len(agentNames) > 0 {
					fmt.Printf("  agents (%s): %s\n", res.InstallMode, strings.Join(agentNames, ", "))
				}
			}
			return nil
		},
	}

	cmd.Flags().BoolVarP(&global, "global", "g", false, "Install globally under user home instead of current project")
	cmd.Flags().StringSliceVarP(&agents, "agent", "a", nil, "Target agent(s): claude, codex, antigravity, pi, dsh, cursor, gemini-cli, opencode, windsurf, all")
	cmd.Flags().StringSliceVar(&skillFlags, "skill", nil, "Specify skill name(s) to install (compatible with `npx skills add --skill`)")
	cmd.Flags().BoolVar(&installAll, "all", false, "Install all skills available in remote storage")
	cmd.Flags().BoolVar(&listOnly, "list", false, "List available skills in remote storage without installing")
	cmd.Flags().BoolVar(&copyMode, "copy", false, "Copy skill files into each agent directory instead of creating symlinks")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip confirmation prompts")
	return cmd
}

func printRemoteSkills(cmd *cobra.Command, svc *syncer.Service) error {
	idx, err := svc.GetIndex(cmd.Context())
	if err != nil {
		return err
	}
	if len(idx.Skills) == 0 {
		fmt.Printf("No remote skills found in %s/%s (prefix: %s).\n", svc.Store.Name(), svc.BucketName, svc.Prefix)
		return nil
	}
	names := make([]string, 0, len(idx.Skills))
	for name := range idx.Skills {
		names = append(names, name)
	}
	sort.Strings(names)

	fmt.Printf("Remote skills in %s/%s (%d):\n", svc.Store.Name(), svc.BucketName, len(names))
	for _, name := range names {
		item := idx.Skills[name]
		desc := item.Description
		if len(desc) > 72 {
			desc = desc[:69] + "..."
		}
		if desc != "" {
			fmt.Printf("  • %-28s %-16s (%s) - %s\n", item.Name, item.LatestVersion, item.LatestHash[:12], desc)
		} else {
			fmt.Printf("  • %-28s %-16s (%s)\n", item.Name, item.LatestVersion, item.LatestHash[:12])
		}
	}
	return nil
}
