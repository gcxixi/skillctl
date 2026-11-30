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
		tag          string
		force        bool
		dryRun       bool
	)

	cmd := &cobra.Command{
		Use:     "upload [path]",
		Aliases: []string{"push", "publish"},
		Short:   "Package and upload local skill(s) to R2 or Alibaba Cloud OSS",
		Example: `  # Upload a single skill folder
  skillctl upload ./skills/bark-notify

  # Upload all skills discovered under a repository root
  skillctl upload . --all

  # Upload specific skills with an explicit version tag using the OSS profile
  skillctl upload . --skill x-to-md --tag v1.1.0 -p oss`,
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
					ver := tag
					if ver == "" {
						ver = sk.Version
					}
					if ver == "" {
						ver = "rev-" + sk.TreeHash[:12]
					}
					fmt.Printf("[DRY-RUN] %s (%s) | files=%d | raw=%dB | hash=%s\n",
						sk.Name, ver, sk.FileCount, sk.TotalBytes, sk.TreeHash[:12])
				}
				return nil
			}

			svc, _, err := rootOpts.initSyncService(cmd.Context())
			if err != nil {
				return err
			}

			uploadedCount := 0
			skippedCount := 0
			for _, sk := range discovered {
				res, err := svc.Upload(cmd.Context(), sk, syncer.UploadOptions{
					Tag:    tag,
					Force:  force,
					DryRun: false,
				})
				if err != nil {
					return err
				}
				if res.Skipped {
					skippedCount++
					fmt.Printf("= %s@%s up-to-date (hash %s, skipped)\n", res.Name, res.Version, res.TreeHash[:12])
				} else {
					uploadedCount++
					fmt.Printf("✓ uploaded %s@%s -> %s/%s (%d bytes, hash %s)\n",
						res.Name, res.Version, svc.Store.Name(), res.BlobKey, res.ArchiveBytes, res.TreeHash[:12])
				}
			}
			fmt.Printf("\nDone: %d uploaded, %d skipped (total %d).\n", uploadedCount, skippedCount, len(discovered))
			return nil
		},
	}

	cmd.Flags().StringSliceVarP(&skillFilters, "skill", "s", nil, "Upload only specific skill name(s) when path contains multiple skills")
	cmd.Flags().BoolVar(&uploadAll, "all", false, "Upload all discovered skills under path")
	cmd.Flags().StringVarP(&tag, "tag", "t", "", "Explicit version tag (defaults to SKILL.md frontmatter version or content hash)")
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Force re-upload even if remote TreeHash is identical")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Inspect and compute hashes without uploading to remote storage")
	return cmd
}
