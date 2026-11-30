package cli

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/gcxixi/skillctl/internal/config"
	"github.com/gcxixi/skillctl/internal/keychain"
)

func newAuthCmd(rootOpts *rootOptions) *cobra.Command {
	authCmd := &cobra.Command{
		Use:   "auth",
		Short: "Manage R2 / OSS credentials safely in macOS Keychain (security)",
	}

	authCmd.AddCommand(
		newAuthSetCmd(rootOpts),
		newAuthStatusCmd(rootOpts),
		newAuthDeleteCmd(rootOpts),
	)
	return authCmd
}

func newAuthSetCmd(rootOpts *rootOptions) *cobra.Command {
	var (
		accessKeyID     string
		secretAccessKey string
		sessionToken    string
		serviceName     string
	)

	cmd := &cobra.Command{
		Use:   "set [profile]",
		Short: "Store AccessKeyID & SecretAccessKey into macOS Keychain (security)",
		Example: `  # Interactive hidden-input prompt (recommended, leaves zero trace in shell history)
  skillctl auth set r2
  skillctl auth set oss

  # Non-interactive flags
  skillctl auth set r2 --access-key-id AKIA... --secret-access-key ...`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			kc := keychain.Default()
			if !kc.Available() {
				return fmt.Errorf("%w (on headless systems without keychain, use SKILLCTL_ACCESS_KEY_ID / SKILLCTL_SECRET_ACCESS_KEY)", keychain.ErrUnsupported)
			}

			cfg, _, _ := rootOpts.loadConfig()
			profile := rootOpts.profile
			if len(args) > 0 {
				profile = args[0]
			}
			if profile == "" && cfg != nil && cfg.DefaultProfile != "" {
				profile = cfg.DefaultProfile
			}
			if profile == "" {
				profile = "default"
			}

			svc := strings.TrimSpace(serviceName)
			if svc == "" && cfg != nil {
				if p, ok := cfg.Profiles[profile]; ok && p.KeychainService != "" {
					svc = p.KeychainService
				}
			}
			if svc == "" {
				svc = keychain.DefaultService
			}

			ak := strings.TrimSpace(accessKeyID)
			if ak == "" {
				val, err := promptLine(fmt.Sprintf("Access Key ID for profile %q: ", profile), false)
				if err != nil {
					return err
				}
				ak = strings.TrimSpace(val)
			}

			sk := strings.TrimSpace(secretAccessKey)
			if sk == "" {
				val, err := promptLine(fmt.Sprintf("Secret Access Key for profile %q: ", profile), true)
				if err != nil {
					return err
				}
				sk = strings.TrimSpace(val)
			}

			if ak == "" || sk == "" {
				return errors.New("both access_key_id and secret_access_key are required")
			}

			if err := kc.Set(svc, keychain.AccountAccessKeyID(profile), ak); err != nil {
				return err
			}
			if err := kc.Set(svc, keychain.AccountSecretAccessKey(profile), sk); err != nil {
				return err
			}
			if strings.TrimSpace(sessionToken) != "" {
				if err := kc.Set(svc, keychain.AccountSessionToken(profile), strings.TrimSpace(sessionToken)); err != nil {
					return err
				}
			}

			fmt.Printf("✓ Stored credentials for profile %q in %s\n", profile, kc.BackendName())
			fmt.Printf("  service: %s\n", svc)
			fmt.Printf("  access_key_id:     %s (account: %s)\n", keychain.Mask(ak), keychain.AccountAccessKeyID(profile))
			fmt.Printf("  secret_access_key: %s (account: %s)\n", keychain.Mask(sk), keychain.AccountSecretAccessKey(profile))
			return nil
		},
	}

	cmd.Flags().StringVar(&accessKeyID, "access-key-id", "", "Access Key ID (omit for interactive prompt)")
	cmd.Flags().StringVar(&secretAccessKey, "secret-access-key", "", "Secret Access Key (omit for hidden interactive prompt)")
	cmd.Flags().StringVar(&sessionToken, "session-token", "", "Optional STS session token")
	cmd.Flags().StringVar(&serviceName, "service", "", "Keychain service name (default: skillctl)")
	return cmd
}

func newAuthStatusCmd(rootOpts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "status [profile]",
		Short: "Verify credential resolution and masking status without exposing secrets",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			kc := keychain.Default()
			cfg, cfgPath, err := rootOpts.loadConfig()
			if err != nil {
				return err
			}

			var profiles []string
			if len(args) > 0 {
				profiles = []string{args[0]}
			} else if rootOpts.profile != "" {
				profiles = []string{rootOpts.profile}
			} else if cfg != nil && len(cfg.Profiles) > 0 {
				for name := range cfg.Profiles {
					profiles = append(profiles, name)
				}
				sort.Strings(profiles)
			} else {
				profiles = []string{"default"}
			}

			fmt.Printf("Keychain backend: %s (available=%v)\n", kc.BackendName(), kc.Available())
			fmt.Printf("Config file:      %s\n\n", cfgPath)

			for _, name := range profiles {
				var prof config.Profile
				if cfg != nil {
					prof = cfg.Profiles[name]
				}
				provider := prof.Provider
				if provider == "" {
					provider = os.Getenv("SKILLCTL_PROVIDER")
				}
				if provider == "" {
					provider = "r2"
				}
				creds, err := config.ResolveCredentials(name, prof, provider, kc)
				if err != nil {
					fmt.Printf("• [%s] error: %v\n", name, err)
					continue
				}
				fmt.Printf("• [%s] provider=%s | source=%s | ak=%s | sk=%s\n",
					name, provider, creds.Source, keychain.Mask(creds.AccessKeyID), keychain.Mask(creds.SecretAccessKey))
			}
			return nil
		},
	}
}

func newAuthDeleteCmd(rootOpts *rootOptions) *cobra.Command {
	var serviceName string
	cmd := &cobra.Command{
		Use:   "delete <profile>",
		Short: "Remove stored credentials for a profile from macOS Keychain (security)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			kc := keychain.Default()
			if !kc.Available() {
				return keychain.ErrUnsupported
			}
			profile := args[0]
			svc := strings.TrimSpace(serviceName)
			if svc == "" {
				if cfg, _, err := rootOpts.loadConfig(); err == nil && cfg != nil {
					if p, ok := cfg.Profiles[profile]; ok && p.KeychainService != "" {
						svc = p.KeychainService
					}
				}
			}
			if svc == "" {
				svc = keychain.DefaultService
			}
			if err := kc.Delete(svc, keychain.AccountAccessKeyID(profile)); err != nil {
				return err
			}
			if err := kc.Delete(svc, keychain.AccountSecretAccessKey(profile)); err != nil {
				return err
			}
			_ = kc.Delete(svc, keychain.AccountSessionToken(profile))
			fmt.Printf("✓ Deleted keychain credentials for profile %q (service=%s)\n", profile, svc)
			return nil
		},
	}
	cmd.Flags().StringVar(&serviceName, "service", "", "Keychain service name (default: skillctl)")
	return cmd
}

func newConfigCmd(rootOpts *rootOptions) *cobra.Command {
	cfgCmd := &cobra.Command{
		Use:   "config",
		Short: "Initialize or inspect skillctl configuration",
	}

	var force bool
	initCmd := &cobra.Command{
		Use:   "init",
		Short: "Create starter ~/.config/skillctl/config.toml (without plaintext secrets)",
		RunE: func(_ *cobra.Command, _ []string) error {
			cfgPath, err := rootOpts.resolveConfigPath()
			if err != nil {
				return err
			}
			if !force {
				if _, err := os.Stat(cfgPath); err == nil {
					return fmt.Errorf("config already exists at %s (pass --force to overwrite)", cfgPath)
				}
			}
			if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(cfgPath, []byte(config.SampleTOML()), 0o600); err != nil {
				return err
			}
			fmt.Printf("✓ Created %s\n", cfgPath)
			fmt.Println("Next step: edit bucket/account_id/region in config.toml, then store secrets via `skillctl auth set r2` or `skillctl auth set oss`.")
			return nil
		},
	}
	initCmd.Flags().BoolVarP(&force, "force", "f", false, "Overwrite existing config file")

	pathCmd := &cobra.Command{
		Use:   "path",
		Short: "Print resolved config file path",
		RunE: func(_ *cobra.Command, _ []string) error {
			p, err := rootOpts.resolveConfigPath()
			if err != nil {
				return err
			}
			fmt.Println(p)
			return nil
		},
	}

	showCmd := &cobra.Command{
		Use:   "show",
		Short: "Display loaded profiles with redacted credentials",
		RunE: func(_ *cobra.Command, _ []string) error {
			cfg, cfgPath, err := rootOpts.loadConfig()
			if err != nil {
				return err
			}
			fmt.Printf("Config path:     %s\n", cfgPath)
			fmt.Printf("Default profile: %s\n", cfg.DefaultProfile)
			fmt.Printf("Default agents:  %s\n", strings.Join(cfg.DefaultAgents, ", "))
			fmt.Printf("Install mode:    %s\n", cfg.InstallMode)
			if len(cfg.Profiles) == 0 {
				fmt.Println("Profiles:        (none)")
				return nil
			}
			names := make([]string, 0, len(cfg.Profiles))
			for k := range cfg.Profiles {
				names = append(names, k)
			}
			sort.Strings(names)
			fmt.Println("Profiles:")
			for _, name := range names {
				p := cfg.Profiles[name]
				fmt.Printf("  [%s] provider=%s bucket=%s prefix=%s account_id=%s region=%s endpoint=%s\n",
					name, p.Provider, p.Bucket, p.Prefix, p.AccountID, p.Region, p.Endpoint)
			}
			return nil
		},
	}

	cfgCmd.AddCommand(initCmd, showCmd, pathCmd)
	return cfgCmd
}

func newVersionCmd(info BuildInfo) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print skillctl version information",
		Run: func(_ *cobra.Command, _ []string) {
			fmt.Printf("skillctl %s (commit: %s, built: %s)\n", info.Version, info.Commit, info.Date)
		},
	}
}

func promptLine(prompt string, secret bool) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	if secret && term.IsTerminal(int(os.Stdin.Fd())) {
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil && len(line) == 0 {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}
