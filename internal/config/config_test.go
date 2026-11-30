package config_test

import (
	"testing"

	"github.com/gcxixi/skillctl/internal/config"
	"github.com/gcxixi/skillctl/internal/keychain"
)

func TestResolveCredentialsFromKeychainAndURI(t *testing.T) {
	t.Setenv("SKILLCTL_ACCESS_KEY_ID", "")
	t.Setenv("SKILLCTL_SECRET_ACCESS_KEY", "")
	t.Setenv("R2_ACCESS_KEY_ID", "")
	t.Setenv("R2_SECRET_ACCESS_KEY", "")
	t.Setenv("OSS_ACCESS_KEY_ID", "")
	t.Setenv("OSS_ACCESS_KEY_SECRET", "")

	mem := keychain.NewMemoryStore()
	if err := mem.Set("skillctl", "r2/access_key_id", "AKIA_KEYCHAIN_1234"); err != nil {
		t.Fatal(err)
	}
	if err := mem.Set("skillctl", "r2/secret_access_key", "SECRET_KEYCHAIN_9876"); err != nil {
		t.Fatal(err)
	}

	cfg := &config.File{
		DefaultProfile: "r2",
		Profiles: map[string]config.Profile{
			"r2": {
				Provider:  "r2",
				AccountID: "acct-123",
				Bucket:    "my-skills",
			},
			"oss-uri": {
				Provider:        "oss",
				Region:          "cn-shanghai",
				Bucket:          "oss-skills",
				AccessKeyID:     "security://custom-svc/my-ak",
				SecretAccessKey: "security://custom-svc/my-sk",
			},
		},
	}

	sc, profName, creds, err := config.ResolveStorageConfig(cfg, "r2", mem)
	if err != nil {
		t.Fatalf("ResolveStorageConfig r2 failed: %v", err)
	}
	if profName != "r2" || sc.AccessKeyID != "AKIA_KEYCHAIN_1234" || sc.SecretAccessKey != "SECRET_KEYCHAIN_9876" {
		t.Fatalf("unexpected resolved credentials: %+v", sc)
	}
	if creds.PlaintextWarn {
		t.Fatal("did not expect PlaintextWarn for keychain-backed credentials")
	}

	_ = mem.Set("custom-svc", "my-ak", "LTAI_URI_AK")
	_ = mem.Set("custom-svc", "my-sk", "OSS_URI_SK")

	scOSS, _, credsOSS, err := config.ResolveStorageConfig(cfg, "oss-uri", mem)
	if err != nil {
		t.Fatalf("ResolveStorageConfig oss-uri failed: %v", err)
	}
	if scOSS.AccessKeyID != "LTAI_URI_AK" || scOSS.SecretAccessKey != "OSS_URI_SK" || credsOSS.Source != "keychain(uri)" {
		t.Fatalf("unexpected URI credentials: %+v (%+v)", scOSS, credsOSS)
	}

	if got := keychain.Mask("AKIA_KEYCHAIN_1234"); got != "AKIA****1234" {
		t.Fatalf("unexpected masked secret: %q", got)
	}
}
