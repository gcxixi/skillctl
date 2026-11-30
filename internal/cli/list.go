package cli

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/gcxixi/skillctl/internal/agent"
	"github.com/gcxixi/skillctl/internal/lockfile"
	"github.com/gcxixi/skillctl/internal/syncer"
)

func newListCmd(rootOpts *rootOptions) *cobra.Command {
	var (
		global bool
		remote bool
	)

	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List installed local skills or remote index.yaml catalog",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if remote {
				svc, _, err := rootOpts.initSyncService(cmd.Context())
				if err != nil {
					return err
				}
				idx, err := svc.GetIndex(cmd.Context())
				if err != nil {
					return err
				}
				return renderRemoteIndex(svc, idx)
			}

			baseDir, err := resolveBaseDir(global)
			if err != nil {
				return err
			}
			lockPath := lockfile.ResolvePath(global, baseDir)
			lf, err := lockfile.Load(lockPath)
			if err != nil {
				return err
			}
			if len(lf.Skills) == 0 {
				scope := "project"
				if global {
					scope = "global"
				}
				fmt.Printf("No skills installed via skillctl in %s scope (%s).\n", scope, lockPath)
				return nil
			}

			names := make([]string, 0, len(lf.Skills))
			for name := range lf.Skills {
				names = append(names, name)
			}
			sort.Strings(names)

			fmt.Printf("Installed skills (%d) [%s]:\n", len(names), lockPath)
			for _, name := range names {
				e := lf.Skills[name]
				fmt.Printf("  • %-28s (%s) | %s/%s | agents: %s\n",
					e.Name, shortHash(e.TreeHash), e.Provider, e.Bucket, strings.Join(e.Agents, ","))
			}
			return nil
		},
	}

	cmd.Flags().BoolVarP(&global, "global", "g", false, "List globally installed skills")
	cmd.Flags().BoolVarP(&remote, "remote", "r", false, "List skills from remote index.yaml")
	return cmd
}

func newRemoveCmd(_ *rootOptions) *cobra.Command {
	var global bool

	cmd := &cobra.Command{
		Use:     "remove <skill...>",
		Aliases: []string{"rm", "uninstall"},
		Short:   "Remove installed skill(s) from local canonical and agent directories",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			baseDir, err := resolveBaseDir(global)
			if err != nil {
				return err
			}
			for _, name := range args {
				removed, err := syncer.Remove(name, global, baseDir)
				if err != nil {
					return err
				}
				if len(removed) == 0 {
					fmt.Printf("- %s was not installed\n", name)
				} else {
					fmt.Printf("✓ removed %s (%d path(s) cleaned)\n", name, len(removed))
				}
			}
			return nil
		},
	}

	cmd.Flags().BoolVarP(&global, "global", "g", false, "Remove from global user scope")
	return cmd
}

func newReindexCmd(rootOpts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "reindex",
		Short: "Rebuild remote index.yaml by scanning packages/*.tgz in R2/OSS",
		Example: `  # Scan packages/*.tgz on default profile and regenerate index.yaml
  skillctl reindex

  # Rebuild index.yaml on Alibaba Cloud OSS profile
  skillctl reindex -p oss`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, _, err := rootOpts.initSyncService(cmd.Context())
			if err != nil {
				return err
			}
			idx, err := svc.Reindex(cmd.Context())
			if err != nil {
				return err
			}
			fmt.Printf("✓ Rebuilt %s/%s/%s/index.yaml (%d skill(s) indexed)\n",
				svc.Store.Name(), svc.BucketName, svc.Prefix, len(idx.Skills))
			return renderRemoteIndex(svc, idx)
		},
	}
}

func newAgentsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "agents",
		Short: "List supported AI coding agents, aliases, and target skill paths",
		RunE: func(_ *cobra.Command, _ []string) error {
			home, _ := os.UserHomeDir()
			fmt.Println("Supported AI Agents:")
			for _, sp := range agent.BuiltinSpecs {
				status := " "
				if sp.IsDetected(home) {
					status = "✓"
				}
				fmt.Printf("  [%s] %-16s aliases: %-26s global: ~/%s | project: %s\n",
					status, sp.ID, strings.Join(sp.Aliases, ","), sp.GlobalRelDir, sp.ProjectRelDir)
			}
			fmt.Println("\n([✓] indicates host agent directory detected under your $HOME)")
			return nil
		},
	}
}
