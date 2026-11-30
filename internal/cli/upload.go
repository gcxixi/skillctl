package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/gcxixi/skillctl/internal/skill"
	"github.com/gcxixi/skillctl/internal/syncer"
)

func newUploadCmd(rootOpts *rootOptions) *cobra.Command {
	var (
		skillFilters []string
		uploadAll    bool
		force        bool
		dryRun       bool
	)

	cmd := &cobra.Command{
		Use:     "upload [path]",
		Aliases: []string{"push", "publish"},
		Short:   "Package skill(s) as .tgz and sync global index.yaml to R2 or Alibaba Cloud OSS",
		Example: `  # Upload a single skill folder
  skillctl upload ./skills/bark-notify

  # Upload all skills discovered under a repository root
  skillctl upload . --all

  # Upload specific skill(s) using the OSS profile
  skillctl upload . --skill x-to-md -p oss`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			targetPath := "."
			if len(args) > 0 {
				targetPath = args[0]
			}

			filters := skillFilters
			if uploadAll {
				filters = nil
			}

			discovered, err := skill.Discover(targetPath, filters)
			if err != nil {
				return err
			}

			if dryRun {
				for _, sk := range discovered {
					fmt.Printf("[DRY-RUN] %-28s | files=%d | raw=%dB | treeHash=%s\n",
						sk.Name, sk.FileCount, sk.TotalBytes, sk.TreeHash[:12])
				}
				return nil
			}

			svc, _, err := rootOpts.initSyncService(cmd.Context())
			if err != nil {
				return err
			}

			results, err := svc.UploadBatch(cmd.Context(), discovered, syncer.UploadOptions{
				Force:  force,
				DryRun: false,
			})
			if err != nil {
				return err
			}

			uploadedCount := 0
			skippedCount := 0
			for _, res := range results {
				if res.Skipped {
					skippedCount++
					fmt.Printf("= %-28s up-to-date (treeHash %s, skipped)\n", res.Name, res.TreeHash[:12])
				} else {
					uploadedCount++
					fmt.Printf("✓ uploaded %-20s -> %s/%s (%d bytes, treeHash %s)\n",
						res.Name, svc.Store.Name(), res.ObjectKey, res.ArchiveBytes, res.TreeHash[:12])
				}
			}
			fmt.Printf("\nDone: %d uploaded, %d skipped (total %d, index: %s/index.yaml).\n",
				uploadedCount, skippedCount, len(results), svc.Prefix)
			return nil
		},
	}

	cmd.Flags().StringSliceVarP(&skillFilters, "skill", "s", nil, "Upload only specific skill name(s) when path contains multiple skills")
	cmd.Flags().BoolVar(&uploadAll, "all", false, "Upload all discovered skills under path")
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Force re-upload .tgz and refresh index.yaml even if treeHash matches")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Inspect and compute hashes without uploading to remote storage")
	return cmd
}
