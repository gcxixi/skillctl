package localfs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/gcxixi/skillctl/internal/storage"
)

// Provider implements storage.Provider over a local directory for offline sync and deterministic unit testing.
type Provider struct {
	root string
}

// New creates a local filesystem storage provider rooted at rootDir.
func New(rootDir string) (*Provider, error) {
	if strings.TrimSpace(rootDir) == "" {
		return nil, fmt.Errorf("localfs: bucket/root path is required")
	}
	abs, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, fmt.Errorf("localfs: resolve root: %w", err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, fmt.Errorf("localfs: mkdir root: %w", err)
	}
	return &Provider{root: abs}, nil
}

func (p *Provider) Name() string {
	return "localfs"
}

func (p *Provider) resolvePath(key string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(strings.TrimPrefix(key, "/")))
	if clean == "." || strings.HasPrefix(clean, "..") {
		return "", fmt.Errorf("localfs: invalid key %q", key)
	}
	full := filepath.Join(p.root, clean)
	rel, err := filepath.Rel(p.root, full)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("localfs: key escapes root %q", key)
	}
	return full, nil
}

func (p *Provider) Put(_ context.Context, key string, body io.Reader, _ int64, _ string) error {
	target, err := p.resolvePath(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".put-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName)
	}()

	if _, err := io.Copy(tmp, body); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, target)
}

func (p *Provider) Get(_ context.Context, key string) (io.ReadCloser, *storage.ObjectMeta, error) {
	target, err := p.resolvePath(key)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, storage.ErrNotFound
		}
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if info.IsDir() {
		_ = f.Close()
		return nil, nil, storage.ErrNotFound
	}
	meta := &storage.ObjectMeta{
		Key:          strings.TrimPrefix(key, "/"),
		Size:         info.Size(),
		LastModified: info.ModTime(),
	}
	return f, meta, nil
}

func (p *Provider) Head(_ context.Context, key string) (*storage.ObjectMeta, error) {
	target, err := p.resolvePath(key)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, storage.ErrNotFound
		}
		return nil, err
	}
	if info.IsDir() {
		return nil, storage.ErrNotFound
	}
	etag, _ := computeFileSHA256(target)
	return &storage.ObjectMeta{
		Key:          strings.TrimPrefix(key, "/"),
		Size:         info.Size(),
		ETag:         etag,
		LastModified: info.ModTime(),
	}, nil
}

func (p *Provider) List(_ context.Context, prefix string) ([]storage.ObjectMeta, error) {
	normPrefix := strings.TrimPrefix(prefix, "/")
	var results []storage.ObjectMeta
	err := filepath.WalkDir(p.root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".put-") {
			return nil
		}
		rel, err := filepath.Rel(p.root, path)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(rel)
		if normPrefix != "" && !strings.HasPrefix(key, normPrefix) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		results = append(results, storage.ObjectMeta{
			Key:          key,
			Size:         info.Size(),
			LastModified: info.ModTime(),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

func (p *Provider) Delete(_ context.Context, key string) error {
	target, err := p.resolvePath(key)
	if err != nil {
		return err
	}
	if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func computeFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
