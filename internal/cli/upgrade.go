package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/gcxixi/skillctl/internal/selfupdate"
)

func newUpgradeCmd(info BuildInfo) *cobra.Command {
	var (
		targetVer string
		checkOnly bool
		force     bool
	)

	cmd := &cobra.Command{
		Use:     "upgrade",
		Aliases: []string{"self-update"},
		Short:   "Upgrade skillctl itself to the latest GitHub Release in-place",
		Example: `  # Upgrade the currently running skillctl binary to the latest GitHub Release
  skillctl upgrade

  # Only check if a newer skillctl Release is available
  skillctl upgrade --check

  # Force install a specific Release version to the current binary path
  skillctl upgrade --version v0.3.0 --force`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			execPath, err := selfupdate.CurrentExecutablePath()
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Current binary: %s (%s)\n", execPath, info.Version)

			res, err := selfupdate.Run(cmd.Context(), selfupdate.Options{
				CurrentVersion: info.Version,
				TargetTag:      targetVer,
				ExecutablePath: execPath,
				Force:          force,
				CheckOnly:      checkOnly,
			})
			if err != nil {
				return err
			}

			switch {
			case res.UpToDate:
				fmt.Fprintf(out, "= skillctl is already up-to-date (%s) at %s\n", res.LatestVersion, res.ExecutablePath)
			case res.CheckOnly:
				fmt.Fprintf(out, "↑ New release available: %s (asset: %s)\n  Run `skillctl upgrade` to install into %s\n",
					res.LatestVersion, res.AssetName, res.ExecutablePath)
			case res.Updated:
				fmt.Fprintf(out, "✓ Upgraded skillctl to %s (%s)\n  Installed at: %s\n",
					res.LatestVersion, res.AssetName, res.ExecutablePath)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&targetVer, "version", "", "Upgrade/pin to a specific release tag (default: latest)")
	cmd.Flags().BoolVar(&checkOnly, "check", false, "Only check for a newer release without replacing the binary")
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Force re-download and replace even if already at target version")
	return cmd
}
