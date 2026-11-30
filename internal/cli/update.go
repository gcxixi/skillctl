package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

func newUpdateCmd(rootOpts *rootOptions) *cobra.Command {
	var (
		global    bool
		checkOnly bool
		yes       bool
	)

	cmd := &cobra.Command{
		Use:     "update [skill...]",
		Aliases: []string{"upgrade", "up"},
		Short:   "Sync installed skill(s) against remote index.yaml",
		Example: `  # Update all globally installed skills
  skillctl update -g

  # Check for available updates without modifying local files
  skillctl update -g --check

  # Update a single skill in the current project
  skillctl update x-to-md`,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = yes
			return runUpdateOrCheck(cmd, rootOpts, args, global, checkOnly)
		},
	}

	cmd.Flags().BoolVarP(&global, "global", "g", false, "Update globally installed skills")
	cmd.Flags().BoolVar(&checkOnly, "check", false, "Only check for updates without applying changes")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip confirmation prompts")
	return cmd
}

func newCheckCmd(rootOpts *rootOptions) *cobra.Command {
	var global bool
	cmd := &cobra.Command{
		Use:   "check [skill...]",
		Short: "Check if remote index.yaml has newer hashes for installed skills",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runUpdateOrCheck(cmd, rootOpts, args, global, true)
		},
	}
	cmd.Flags().BoolVarP(&global, "global", "g", false, "Check globally installed skills")
	return cmd
}

func runUpdateOrCheck(cmd *cobra.Command, rootOpts *rootOptions, args []string, global bool, checkOnly bool) error {
	baseDir, err := resolveBaseDir(global)
	if err != nil {
		return err
	}
	svc, _, err := rootOpts.initSyncService(cmd.Context())
	if err != nil {
		return err
	}

	statuses, err := svc.Update(cmd.Context(), args, global, baseDir, checkOnly)
	if err != nil {
		return err
	}
	if len(statuses) == 0 {
		scope := "project"
		if global {
			scope = "global"
		}
		fmt.Printf("No skills managed by skillctl found in %s scope.\n", scope)
		return nil
	}

	outdated := 0
	updated := 0
	for _, st := range statuses {
		switch {
		case st.MissingRemote:
			fmt.Printf("! %-28s missing in remote index.yaml (local %s)\n", st.Name, shortHash(st.LocalHash))
		case !st.NeedsUpdate:
			fmt.Printf("= %-28s up-to-date (%s)\n", st.Name, shortHash(st.LocalHash))
		case checkOnly:
			outdated++
			fmt.Printf("↑ %-28s update available: %s -> %s\n",
				st.Name, shortHash(st.LocalHash), shortHash(st.RemoteHash))
		case st.Updated:
			updated++
			fmt.Printf("✓ %-28s updated: %s -> %s\n",
				st.Name, shortHash(st.LocalHash), shortHash(st.RemoteHash))
		}
	}

	if checkOnly {
		fmt.Printf("\nSummary: %d update(s) available out of %d installed skill(s).\n", outdated, len(statuses))
	} else {
		fmt.Printf("\nSummary: %d updated, %d already up-to-date.\n", updated, len(statuses)-updated)
	}
	return nil
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}
