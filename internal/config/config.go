package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/gcxixi/skillctl/internal/keychain"
	"github.com/gcxixi/skillctl/internal/storage"
)

// Profile defines storage connection settings for one named remote (e.g. "r2" or "oss").
// Credentials are preferentially stored in macOS `security` Keychain rather than plaintext here.
type Profile struct {
	Provider        string `toml:"provider"`                    // "r2" | "oss" | "localfs"
	Bucket          string `toml:"bucket"`                      // Bucket name
	Prefix          string `toml:"prefix,omitempty"`            // Object key prefix (default: "skills")
	AccountID       string `toml:"account_id,omitempty"`        // Cloudflare Account ID (for R2)
	Region          string `toml:"region,omitempty"`            // OSS region (e.g. "cn-hangzhou")
	Endpoint        string `toml:"endpoint,omitempty"`          // Optional custom endpoint
	UseCName        bool   `toml:"use_cname,omitempty"`         // OSS custom domain CNAME
	UseInternal     bool   `toml:"use_internal,omitempty"`      // OSS internal VPC endpoint
	UsePathStyle    bool   `toml:"use_path_style,omitempty"`    // S3 path-style addressing
	KeychainService string `toml:"keychain_service,omitempty"`  // Custom `security -s <service>` name (default: "skillctl")
	AccessKeyID     string `toml:"access_key_id,omitempty"`     // Optional `security://<service>/<account>` URI
	SecretAccessKey string `toml:"secret_access_key,omitempty"` // Optional `security://<service>/<account>` URI
	SessionToken    string `toml:"session_token,omitempty"`     // Optional `security://<service>/<account>` URI
}

// File represents `~/.config/skillctl/config.toml`.
type File struct {
	DefaultProfile string             `toml:"default_profile"`
	DefaultAgents  []string           `toml:"default_agents,omitempty"`
	InstallMode    string             `toml:"install_mode,omitempty"` // "symlink" | "copy"
	Profiles       map[string]Profile `toml:"profiles"`
}

// ResolvedCredentials records resolved secrets and their provenance without leaking plaintext in logs.
type ResolvedCredentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
	Source          string // e.g. "env", "security://...", "keychain(skillctl)", "config(plaintext)"
	PlaintextWarn   bool
}

// DefaultConfigPath returns `~/.config/skillctl/config.toml` (or `$SKILLCTL_CONFIG`).
func DefaultConfigPath() (string, error) {
	if envPath := strings.TrimSpace(os.Getenv("SKILLCTL_CONFIG")); envPath != "" {
		return envPath, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "skillctl", "config.toml"), nil
}

// Load reads a TOML config file; if missing, returns an empty initialized File without error.
func Load(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &File{Profiles: make(map[string]Profile)}, nil
		}
		return nil, err
	}
	var cfg File
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config %q: %w", path, err)
	}
	if cfg.Profiles == nil {
		cfg.Profiles = make(map[string]Profile)
	}
	return &cfg, nil
}

// SampleTOML generates a clean starter configuration with zero plaintext secrets.
func SampleTOML() string {
	return `# skillctl configuration file
# Store your R2 / OSS AccessKey & SecretKey securely in macOS Keychain (` + "`security`" + `):
#   skillctl auth set --profile r2
#   skillctl auth set --profile oss

default_profile = "r2"
default_agents = ["claude-code", "codex", "antigravity", "pi", "dsh"]
install_mode = "symlink" # "symlink" or "copy"

[profiles.r2]
provider = "r2"
account_id = "YOUR_CLOUDFLARE_ACCOUNT_ID"
bucket = "my-skills"
prefix = "skills"
# Optional: reference custom ` + "`security`" + ` entries directly via URI:
# access_key_id = "security://skillctl/r2/access_key_id"
# secret_access_key = "security://skillctl/r2/secret_access_key"

[profiles.oss]
provider = "oss"
region = "cn-hangzhou"
bucket = "my-skills"
prefix = "skills"
# endpoint = "oss-cn-hangzhou.aliyuncs.com"
`
}

// ResolveStorageConfig merges CLI profile selection, environment variables, TOML profile, and Keychain credentials.
func ResolveStorageConfig(cfg *File, requestedProfile string, kc keychain.Store) (storage.Config, string, *ResolvedCredentials, error) {
	profileName := strings.TrimSpace(requestedProfile)
	if profileName == "" {
		profileName = strings.TrimSpace(os.Getenv("SKILLCTL_PROFILE"))
	}
	if profileName == "" && cfg != nil {
		profileName = strings.TrimSpace(cfg.DefaultProfile)
	}

	var prof Profile
	if cfg != nil && profileName != "" {
		if p, ok := cfg.Profiles[profileName]; ok {
			prof = p
		} else if os.Getenv("SKILLCTL_PROVIDER") == "" {
			return storage.Config{}, "", nil, fmt.Errorf("profile %q not found in config (run `skillctl config init` or pass env vars)", profileName)
		}
	}
	if profileName == "" {
		profileName = "default"
	}

	// Environment variable overrides
	provider := firstNonEmpty(os.Getenv("SKILLCTL_PROVIDER"), prof.Provider)
	bucket := firstNonEmpty(os.Getenv("SKILLCTL_BUCKET"), prof.Bucket)
	prefix := firstNonEmpty(os.Getenv("SKILLCTL_PREFIX"), prof.Prefix, "skills")
	accountID := firstNonEmpty(os.Getenv("SKILLCTL_ACCOUNT_ID"), os.Getenv("R2_ACCOUNT_ID"), prof.AccountID)
	region := firstNonEmpty(os.Getenv("SKILLCTL_REGION"), os.Getenv("OSS_REGION"), prof.Region)
	endpoint := firstNonEmpty(os.Getenv("SKILLCTL_ENDPOINT"), prof.Endpoint)

	if provider == "" {
		return storage.Config{}, profileName, nil, errors.New("storage provider is not configured (run `skillctl config init` and `skillctl auth set`, or set SKILLCTL_PROVIDER)")
	}

	creds, err := ResolveCredentials(profileName, prof, provider, kc)
	if err != nil {
		return storage.Config{}, profileName, nil, err
	}

	sc := storage.Config{
		Provider:        provider,
		Bucket:          bucket,
		Prefix:          prefix,
		AccountID:       accountID,
		Region:          region,
		Endpoint:        endpoint,
		UseCName:        prof.UseCName,
		UseInternal:     prof.UseInternal,
		UsePathStyle:    prof.UsePathStyle,
		AccessKeyID:     creds.AccessKeyID,
		SecretAccessKey: creds.SecretAccessKey,
		SessionToken:    creds.SessionToken,
	}
	return sc, profileName, creds, nil
}

// ResolveCredentials resolves AccessKeyID and SecretAccessKey with strict precedence:
// 1. Environment variables (SKILLCTL_* or provider-specific R2_* / OSS_*)
// 2. Explicit `security://<service>/<account>` URI in config.toml
// 3. Default macOS `security` Keychain entry (`service="skillctl"`, `account="<profile>/..."`)
// 4. Plaintext config fallback (emits warning)
func ResolveCredentials(profileName string, prof Profile, provider string, kc keychain.Store) (*ResolvedCredentials, error) {
	if kc == nil {
		kc = keychain.Default()
	}

	// Local filesystem provider requires no cloud credentials
	if strings.EqualFold(provider, "localfs") || strings.EqualFold(provider, "fs") || strings.EqualFold(provider, "local") {
		return &ResolvedCredentials{Source: "none(localfs)"}, nil
	}

	// 1. Check environment variables
	envAK := firstNonEmpty(os.Getenv("SKILLCTL_ACCESS_KEY_ID"), providerEnvAK(provider))
	envSK := firstNonEmpty(os.Getenv("SKILLCTL_SECRET_ACCESS_KEY"), providerEnvSK(provider))
	envST := firstNonEmpty(os.Getenv("SKILLCTL_SESSION_TOKEN"), os.Getenv("OSS_SESSION_TOKEN"))
	if envAK != "" && envSK != "" {
		return &ResolvedCredentials{
			AccessKeyID:     envAK,
			SecretAccessKey: envSK,
			SessionToken:    envST,
			Source:          "environment",
		}, nil
	}

	// 2. Check explicit `security://` URI in config fields
	akVal, akFromURI, err := resolveFieldOrURI(prof.AccessKeyID, kc)
	if err != nil {
		return nil, fmt.Errorf("resolve access_key_id: %w", err)
	}
	skVal, skFromURI, err := resolveFieldOrURI(prof.SecretAccessKey, kc)
	if err != nil {
		return nil, fmt.Errorf("resolve secret_access_key: %w", err)
	}
	stVal, _, err := resolveFieldOrURI(prof.SessionToken, kc)
	if err != nil {
		return nil, fmt.Errorf("resolve session_token: %w", err)
	}

	if akFromURI && skFromURI && akVal != "" && skVal != "" {
		return &ResolvedCredentials{
			AccessKeyID:     akVal,
			SecretAccessKey: skVal,
			SessionToken:    stVal,
			Source:          "keychain(uri)",
		}, nil
	}

	// 3. Lookup default Keychain items for this profile (`security -s skillctl -a <profile>/...`)
	svc := strings.TrimSpace(prof.KeychainService)
	if svc == "" {
		svc = keychain.DefaultService
	}
	if kc.Available() {
		kcAK, errAK := kc.Get(svc, keychain.AccountAccessKeyID(profileName))
		kcSK, errSK := kc.Get(svc, keychain.AccountSecretAccessKey(profileName))
		kcST, _ := kc.Get(svc, keychain.AccountSessionToken(profileName))
		if errAK == nil && errSK == nil && kcAK != "" && kcSK != "" {
			return &ResolvedCredentials{
				AccessKeyID:     kcAK,
				SecretAccessKey: kcSK,
				SessionToken:    kcST,
				Source:          fmt.Sprintf("keychain(%s service=%q)", kc.BackendName(), svc),
			}, nil
		}
	}

	// 4. Plaintext fallback in config.toml (warn user to move into `security`)
	if akVal != "" && skVal != "" {
		return &ResolvedCredentials{
			AccessKeyID:     akVal,
			SecretAccessKey: skVal,
			SessionToken:    stVal,
			Source:          "config(plaintext)",
			PlaintextWarn:   true,
		}, nil
	}

	return &ResolvedCredentials{Source: "missing"}, nil
}

func resolveFieldOrURI(raw string, kc keychain.Store) (val string, fromURI bool, err error) {
	svc, acct, isRef, err := keychain.ParseRef(raw)
	if err != nil {
		return "", true, err
	}
	if !isRef {
		return strings.TrimSpace(raw), false, nil
	}
	if !kc.Available() {
		return "", true, keychain.ErrUnsupported
	}
	secret, err := kc.Get(svc, acct)
	if err != nil {
		return "", true, fmt.Errorf("keychain lookup %s/%s: %w", svc, acct, err)
	}
	return secret, true, nil
}

func providerEnvAK(provider string) string {
	switch strings.ToLower(provider) {
	case "r2", "cloudflare-r2":
		return os.Getenv("R2_ACCESS_KEY_ID")
	case "oss", "aliyun-oss", "alibaba-oss":
		return os.Getenv("OSS_ACCESS_KEY_ID")
	default:
		return ""
	}
}

func providerEnvSK(provider string) string {
	switch strings.ToLower(provider) {
	case "r2", "cloudflare-r2":
		return os.Getenv("R2_SECRET_ACCESS_KEY")
	case "oss", "aliyun-oss", "alibaba-oss":
		return os.Getenv("OSS_ACCESS_KEY_SECRET")
	default:
		return ""
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
