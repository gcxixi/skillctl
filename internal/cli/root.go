package cli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/gcxixi/skillctl/internal/agent"
	"github.com/gcxixi/skillctl/internal/config"
	"github.com/gcxixi/skillctl/internal/keychain"
	"github.com/gcxixi/skillctl/internal/storage/factory"
	"github.com/gcxixi/skillctl/internal/syncer"
)

// BuildInfo holds compile-time version metadata injected via -ldflags.
type BuildInfo struct {
	Version string
	Commit  string
	Date    string
}

type rootOptions struct {
	configPath string
	profile    string
	buildInfo  BuildInfo
}

// NewRootCmd constructs the top-level `skillctl` command tree.
func NewRootCmd(info BuildInfo) *cobra.Command {
	opts := &rootOptions{buildInfo: info}

	root := &cobra.Command{
		Use:   "skillctl",
		Short: "Personal AI Agent Skills manager backed by Cloudflare R2 or Alibaba Cloud OSS",
		Long: `skillctl manages, synchronizes, and installs personal AI coding agent skills
via a ChartMuseum-style global index.yaml and <name>.tgz packages on Cloudflare R2 or Alibaba Cloud OSS,
storing credentials safely in macOS Keychain (security) and mounting skills to Claude, Codex, Antigravity, Pi, DSH, and more.`,
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	root.PersistentFlags().StringVarP(&opts.configPath, "config", "c", "", "Path to config file (default: ~/.config/skillctl/config.toml)")
	root.PersistentFlags().StringVarP(&opts.profile, "profile", "p", "", "Storage profile name (e.g. r2, oss)")

	root.AddCommand(
		newUploadCmd(opts),
		newInstallCmd(opts),
		newUpdateCmd(opts),
		newUpgradeCmd(info),
		newCheckCmd(opts),
		newSearchCmd(),
		newListCmd(opts),
		newRemoveCmd(opts),
		newReindexCmd(opts),
		newAgentsCmd(),
		newAuthCmd(opts),
		newConfigCmd(opts),
		newVersionCmd(info),
	)
	return root
}

func (o *rootOptions) resolveConfigPath() (string, error) {
	if strings.TrimSpace(o.configPath) != "" {
		return o.configPath, nil
	}
	return config.DefaultConfigPath()
}

func (o *rootOptions) loadConfig() (*config.File, string, error) {
	cfgPath, err := o.resolveConfigPath()
	if err != nil {
		return nil, "", err
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil, cfgPath, err
	}
	return cfg, cfgPath, nil
}

func (o *rootOptions) initSyncService(ctx context.Context) (*syncer.Service, *config.File, error) {
	cfg, _, err := o.loadConfig()
	if err != nil {
		return nil, nil, err
	}
	sc, profileName, creds, err := config.ResolveStorageConfig(cfg, o.profile, keychain.Default())
	if err != nil {
		return nil, cfg, err
	}
	if creds != nil && creds.PlaintextWarn {
		fmt.Fprintf(os.Stderr, "[WARN] Plaintext credentials detected in config.toml for profile %q. Consider moving them to macOS Keychain via: skillctl auth set -p %s\n", profileName, profileName)
	}
	provider, err := factory.New(ctx, sc)
	if err != nil {
		return nil, cfg, err
	}
	return syncer.NewService(provider, sc.Prefix, profileName, sc.Bucket), cfg, nil
}

func resolveTargetAgents(explicit []string, cfg *config.File) ([]agent.Spec, error) {
	if len(explicit) > 0 {
		return agent.Resolve(explicit)
	}
	if cfg != nil && len(cfg.DefaultAgents) > 0 {
		return agent.Resolve(cfg.DefaultAgents)
	}
	home, _ := os.UserHomeDir()
	detected := agent.DetectInstalled(home)
	if len(detected) > 0 {
		return detected, nil
	}
	return agent.Resolve([]string{"claude-code", "codex", "antigravity", "pi", "dsh"})
}

func resolveBaseDir(global bool) (string, error) {
	if global {
		return os.UserHomeDir()
	}
	return os.Getwd()
}
