package keychain

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

const DefaultService = "skillctl"

// ErrNotFound indicates no credential item exists in the system keychain for the given service/account.
var ErrNotFound = errors.New("keychain: credential not found")

// ErrUnsupported indicates no supported keychain CLI is available on the current OS.
var ErrUnsupported = errors.New("keychain: system credential store unavailable on this OS")

// Store abstracts reading and writing secrets to the OS credential store (macOS `security` Keychain, etc.).
type Store interface {
	BackendName() string
	Available() bool
	Set(service, account, secret string) error
	Get(service, account string) (string, error)
	Delete(service, account string) error
}

// Default returns the OS-appropriate credential store implementation.
func Default() Store {
	if runtime.GOOS == "darwin" {
		return &DarwinSecurityStore{binPath: "/usr/bin/security"}
	}
	if runtime.GOOS == "linux" {
		if p, err := exec.LookPath("secret-tool"); err == nil {
			return &LinuxSecretToolStore{binPath: p}
		}
	}
	return &UnsupportedStore{}
}

// AccountAccessKeyID returns the standard keychain account key for a profile's AccessKeyID.
func AccountAccessKeyID(profile string) string {
	return profile + "/access_key_id"
}

// AccountSecretAccessKey returns the standard keychain account key for a profile's SecretAccessKey.
func AccountSecretAccessKey(profile string) string {
	return profile + "/secret_access_key"
}

// AccountSessionToken returns the standard keychain account key for a profile's optional SessionToken.
func AccountSessionToken(profile string) string {
	return profile + "/session_token"
}

// ParseRef parses `security://<service>/<account>` or `keychain://<service>/<account>`.
func ParseRef(val string) (service string, account string, isRef bool, err error) {
	trimmed := strings.TrimSpace(val)
	var rest string
	switch {
	case strings.HasPrefix(trimmed, "security://"):
		rest = strings.TrimPrefix(trimmed, "security://")
	case strings.HasPrefix(trimmed, "keychain://"):
		rest = strings.TrimPrefix(trimmed, "keychain://")
	default:
		return "", "", false, nil
	}
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 || slash == len(rest)-1 {
		return "", "", true, fmt.Errorf("invalid keychain URI %q: expected security://<service>/<account>", val)
	}
	return rest[:slash], rest[slash+1:], true, nil
}

// Mask redacts a credential for safe terminal display (never exposing full plaintext).
func Mask(secret string) string {
	s := strings.TrimSpace(secret)
	if s == "" {
		return "(unset)"
	}
	if len(s) <= 8 {
		return "****"
	}
	return s[:4] + "****" + s[len(s)-4:]
}

// DarwinSecurityStore uses macOS `/usr/bin/security` (Keychain Generic Password).
type DarwinSecurityStore struct {
	binPath string
}

func (d *DarwinSecurityStore) BackendName() string {
	return "macOS Keychain (/usr/bin/security)"
}

func (d *DarwinSecurityStore) Available() bool {
	_, err := exec.LookPath(d.binPath)
	return err == nil
}

func (d *DarwinSecurityStore) Set(service, account, secret string) error {
	if strings.TrimSpace(service) == "" || strings.TrimSpace(account) == "" {
		return errors.New("keychain: service and account must not be empty")
	}
	cmd := exec.Command(d.binPath, "add-generic-password", "-U", "-s", service, "-a", account, "-w", secret)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("security add-generic-password failed: %v (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func (d *DarwinSecurityStore) Get(service, account string) (string, error) {
	cmd := exec.Command(d.binPath, "find-generic-password", "-s", service, "-a", account, "-w")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		// Exit code 44 in macOS `security` corresponds to errSecItemNotFound
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 44 {
			return "", ErrNotFound
		}
		if strings.Contains(stderr.String(), "could not be found") {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("security find-generic-password failed: %v (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimRight(stdout.String(), "\r\n"), nil
}

func (d *DarwinSecurityStore) Delete(service, account string) error {
	cmd := exec.Command(d.binPath, "delete-generic-password", "-s", service, "-a", account)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 44 {
			return nil
		}
		if strings.Contains(stderr.String(), "could not be found") {
			return nil
		}
		return fmt.Errorf("security delete-generic-password failed: %v (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// LinuxSecretToolStore uses libsecret `secret-tool` when available on Linux.
type LinuxSecretToolStore struct {
	binPath string
}

func (l *LinuxSecretToolStore) BackendName() string {
	return "Linux libsecret (secret-tool)"
}

func (l *LinuxSecretToolStore) Available() bool {
	return l.binPath != ""
}

func (l *LinuxSecretToolStore) Set(service, account, secret string) error {
	label := fmt.Sprintf("%s:%s", service, account)
	cmd := exec.Command(l.binPath, "store", "--label="+label, "service", service, "account", account)
	cmd.Stdin = strings.NewReader(secret)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("secret-tool store failed: %v (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func (l *LinuxSecretToolStore) Get(service, account string) (string, error) {
	cmd := exec.Command(l.binPath, "lookup", "service", service, "account", account)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if stdout.Len() == 0 && stderr.Len() == 0 {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("secret-tool lookup failed: %v (%s)", err, strings.TrimSpace(stderr.String()))
	}
	val := strings.TrimRight(stdout.String(), "\r\n")
	if val == "" {
		return "", ErrNotFound
	}
	return val, nil
}

func (l *LinuxSecretToolStore) Delete(service, account string) error {
	cmd := exec.Command(l.binPath, "clear", "service", service, "account", account)
	_ = cmd.Run()
	return nil
}

// UnsupportedStore is used on platforms without a configured CLI keychain tool.
type UnsupportedStore struct{}

func (u *UnsupportedStore) BackendName() string             { return "none" }
func (u *UnsupportedStore) Available() bool                 { return false }
func (u *UnsupportedStore) Set(_, _, _ string) error        { return ErrUnsupported }
func (u *UnsupportedStore) Get(_, _ string) (string, error) { return "", ErrUnsupported }
func (u *UnsupportedStore) Delete(_, _ string) error        { return ErrUnsupported }

// MemoryStore is an in-memory Store implementation for unit tests.
type MemoryStore struct {
	items map[string]string
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{items: make(map[string]string)}
}

func (m *MemoryStore) BackendName() string { return "memory" }
func (m *MemoryStore) Available() bool     { return true }

func (m *MemoryStore) Set(service, account, secret string) error {
	m.items[service+"\x00"+account] = secret
	return nil
}

func (m *MemoryStore) Get(service, account string) (string, error) {
	v, ok := m.items[service+"\x00"+account]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (m *MemoryStore) Delete(service, account string) error {
	delete(m.items, service+"\x00"+account)
	return nil
}
