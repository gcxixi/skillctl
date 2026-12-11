package cli

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/gcxixi/skillctl/internal/agent"
	"github.com/gcxixi/skillctl/internal/skill"
	"github.com/gcxixi/skillctl/internal/syncer"
)

func newUploadCmd(rootOpts *rootOptions) *cobra.Command {
	var (
		fromAgents   []string
		skillFilters []string
		uploadAll    bool
		projectScope bool
		force        bool
		dryRun       bool
	)

	cmd := &cobra.Command{
		Use:     "upload [path | skill...]",
		Aliases: []string{"push", "publish", "bury"},
		Short:   "Validate, package (.tgz), and upload skill(s) from path or a local Agent",
		Example: `  # 1. Upload current directory (strictly validates ./SKILL.md exists & is valid)
  skillctl upload

  # 2. Upload a skill by explicit absolute or relative path (strictly validated)
  skillctl upload /Users/sundust/.gemini/config/skills/bark-notify

  # 3. Upload specific skill(s) installed under a specific local Agent
  skillctl upload -a antigravity -s android-compose-dev
  skillctl upload -a claude rex

  # 4. Upload all valid skills under a specific Agent or multi-skill repository
  skillctl upload -a antigravity --all
  skillctl upload /Users/sundust/workspace/skills --all`,
		RunE: func(cmd *cobra.Command, args []string) error {
			var discovered []*skill.LocalSkill

			if len(fromAgents) > 0 {
				// Mode A: Upload from specified local Agent(s)
				specs, err := agent.Resolve(fromAgents)
				if err != nil {
					return err
				}
				baseDir, err := resolveBaseDir(!projectScope)
				if err != nil {
					return err
				}

				wantedSkills := append([]string{}, skillFilters...)
				wantedSkills = append(wantedSkills, args...)

				if !uploadAll && len(wantedSkills) == 0 {
					return errors.New("when `-a/--agent` is specified, pass `--skill <name>` (or `<name>` argument) or `--all`")
				}

				seen := make(map[string]string)
				for _, sp := range specs {
					// Warn about invalid folders during `--all` on an agent directory so nothing silently surprises the user
					if uploadAll {
						warnInvalidAgentEntries(sp, !projectScope, baseDir)
					}
					found, err := skill.ResolveFromAgent(sp, !projectScope, baseDir, wantedSkills, uploadAll)
					if err != nil {
						return err
					}
					for _, sk := range found {
						if prevPath, dup := seen[sk.Name]; dup {
							if prevPath == sk.Dir {
								continue // Deduplicate identical symlinked canonical skill across multiple agents
							}
							return fmt.Errorf("conflicting skill %q with different paths (%s vs %s); upload one agent at a time", sk.Name, prevPath, sk.Dir)
						}
						seen[sk.Name] = sk.Dir
						discovered = append(discovered, sk)
					}
				}
			} else {
				// Mode B: Upload from current directory, explicit relative/absolute path, or collection
				if len(args) > 1 {
					return errors.New("accepts at most 1 path argument (to upload multiple skills by name from an agent, pass `-a <agent>`)")
				}
				targetPath := "."
				if len(args) == 1 {
					targetPath = args[0]
				}

				if uploadAll || len(skillFilters) > 0 {
					filters := skillFilters
					if uploadAll {
						filters = nil
					}
					var err error
					discovered, err = skill.DiscoverCollection(targetPath, filters)
					if err != nil {
						return err
					}
				} else {
					// Single-directory strict validation: current dir or given path MUST itself be a valid skill!
					sk, err := skill.InspectDir(targetPath)
					if err != nil {
						return err
					}
					discovered = []*skill.LocalSkill{sk}
				}
			}

			if len(discovered) == 0 {
				return errors.New("no valid skills resolved for upload")
			}

			if dryRun {
				for _, sk := range discovered {
					fmt.Printf("[DRY-RUN] ✓ valid %-24s | files=%d | raw=%dB | treeHash=%s | dir=%s\n",
						sk.Name, sk.FileCount, sk.TotalBytes, sk.TreeHash[:12], sk.Dir)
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

	cmd.Flags().StringSliceVarP(&fromAgents, "agent", "a", nil, "Upload skill(s) from specified local agent(s) (e.g. antigravity, claude, codex, pi, dsh)")
	cmd.Flags().StringSliceVarP(&skillFilters, "skill", "s", nil, "Skill name(s) to upload from the target agent or collection directory")
	cmd.Flags().BoolVar(&uploadAll, "all", false, "Upload all valid skills discovered under the target agent or collection directory")
	cmd.Flags().BoolVar(&projectScope, "project", false, "When used with -a/--agent, look in current project agent directory instead of global $HOME")
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Force re-upload .tgz and refresh index.yaml even if treeHash matches")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Validate skill integrity and compute hashes without uploading to remote storage")
	return cmd
}

func warnInvalidAgentEntries(sp agent.Spec, global bool, baseDir string) {
	opts := skill.ScanOptions{
		Agents:        []agent.Spec{sp},
		IncludeGlobal: global,
		IncludeProj:   !global,
		HomeDir:       baseDir,
		ProjectDir:    baseDir,
	}
	entries, err := skill.ScanAgentSkills(opts)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.Valid {
			fmt.Fprintf(os.Stderr, "[WARN] Skipping invalid directory %q in %s: %s\n",
				e.EntryPath, sp.ID, conciseReason(e.InvalidErr))
		}
	}
}
