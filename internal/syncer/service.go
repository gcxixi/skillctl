package syncer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/gcxixi/skillctl/internal/agent"
	"github.com/gcxixi/skillctl/internal/lockfile"
	"github.com/gcxixi/skillctl/internal/skill"
	"github.com/gcxixi/skillctl/internal/storage"
)

const IndexAPIVersion = "v1"

// IndexEntry describes a single skill package in `<prefix>/index.yaml`.
type IndexEntry struct {
	Name        string    `yaml:"name"`
	Description string    `yaml:"description,omitempty"`
	TreeHash    string    `yaml:"treeHash"`
	Digest      string    `yaml:"digest"` // "sha256:<hex>" of the .tgz package
	Size        int64     `yaml:"size"`
	FileCount   int       `yaml:"fileCount,omitempty"`
	Updated     time.Time `yaml:"updated"`
	URL         string    `yaml:"url"` // Relative to prefix, e.g. "packages/bark-notify.tgz"
}

// IndexFile represents the global ChartMuseum-style `<prefix>/index.yaml` catalog.
type IndexFile struct {
	APIVersion string                `yaml:"apiVersion"`
	Generated  time.Time             `yaml:"generated"`
	Skills     map[string]IndexEntry `yaml:"skills"`
}

// Service coordinates remote `index.yaml` + `packages/<name>.tgz` storage and local multi-agent mounts.
type Service struct {
	Store       storage.Provider
	Prefix      string
	ProfileName string
	BucketName  string
}

// NewService creates a syncer Service.
func NewService(store storage.Provider, prefix, profileName, bucketName string) *Service {
	p := strings.Trim(prefix, "/")
	if p == "" {
		p = "skills"
	}
	return &Service{
		Store:       store,
		Prefix:      p,
		ProfileName: profileName,
		BucketName:  bucketName,
	}
}

func (s *Service) indexKey() string {
	return storage.JoinKey(s.Prefix, "index.yaml")
}

func (s *Service) packageRelURL(skillName string) string {
	return "packages/" + skillName + ".tgz"
}

func (s *Service) resolveObjectKey(relURL string) (string, error) {
	cleaned := path.Clean(strings.TrimPrefix(relURL, "/"))
	if cleaned == "." || strings.HasPrefix(cleaned, "..") {
		return "", fmt.Errorf("unsafe package url in index.yaml: %q", relURL)
	}
	return storage.JoinKey(s.Prefix, cleaned), nil
}

// UploadOptions configures skill upload behavior.
type UploadOptions struct {
	Force  bool
	DryRun bool
}

// UploadResult reports the outcome of uploading one skill.
type UploadResult struct {
	Name         string
	TreeHash     string
	Digest       string
	ObjectKey    string
	ArchiveBytes int64
	FileCount    int
	Skipped      bool
	DryRun       bool
}

// Upload packages and uploads a single LocalSkill.
func (s *Service) Upload(ctx context.Context, sk *skill.LocalSkill, opts UploadOptions) (*UploadResult, error) {
	results, err := s.UploadBatch(ctx, []*skill.LocalSkill{sk}, opts)
	if err != nil {
		return nil, err
	}
	return results[0], nil
}

// UploadBatch packages and uploads multiple skills, writing `<prefix>/index.yaml` once at the end
// after all changed `.tgz` archives are safely persisted in object storage.
func (s *Service) UploadBatch(ctx context.Context, skills []*skill.LocalSkill, opts UploadOptions) ([]*UploadResult, error) {
	if len(skills) == 0 {
		return nil, nil
	}

	var idx *IndexFile
	var baseETag string
	if !opts.DryRun {
		var err error
		idx, baseETag, err = s.loadOrInitIndex(ctx)
		if err != nil {
			return nil, err
		}
	}

	results := make([]*UploadResult, 0, len(skills))
	changedEntries := make(map[string]IndexEntry)

	for _, sk := range skills {
		relURL := s.packageRelURL(sk.Name)
		objKey := storage.JoinKey(s.Prefix, relURL)

		var buf bytes.Buffer
		digest, compSize, err := skill.PackDeterministicTarGz(sk.Dir, &buf)
		if err != nil {
			return nil, fmt.Errorf("pack skill %q: %w", sk.Name, err)
		}

		if opts.DryRun {
			results = append(results, &UploadResult{
				Name:         sk.Name,
				TreeHash:     sk.TreeHash,
				Digest:       digest,
				ObjectKey:    objKey,
				ArchiveBytes: compSize,
				FileCount:    sk.FileCount,
				DryRun:       true,
			})
			continue
		}

		prev, exists := idx.Skills[sk.Name]
		if !opts.Force && exists && strings.EqualFold(prev.TreeHash, sk.TreeHash) {
			if _, headErr := s.Store.Head(ctx, objKey); headErr == nil {
				results = append(results, &UploadResult{
					Name:         sk.Name,
					TreeHash:     sk.TreeHash,
					Digest:       prev.Digest,
					ObjectKey:    objKey,
					ArchiveBytes: prev.Size,
					FileCount:    sk.FileCount,
					Skipped:      true,
				})
				continue
			}
		}

		// Upload `<prefix>/packages/<name>.tgz` first before mutating `index.yaml`
		if err := s.Store.Put(ctx, objKey, bytes.NewReader(buf.Bytes()), compSize, "application/gzip"); err != nil {
			return nil, err
		}

		now := time.Now().UTC()
		entry := IndexEntry{
			Name:        sk.Name,
			Description: sk.Description,
			TreeHash:    sk.TreeHash,
			Digest:      digest,
			Size:        compSize,
			FileCount:   sk.FileCount,
			Updated:     now,
			URL:         relURL,
		}
		idx.Skills[sk.Name] = entry
		changedEntries[sk.Name] = entry

		results = append(results, &UploadResult{
			Name:         sk.Name,
			TreeHash:     sk.TreeHash,
			Digest:       digest,
			ObjectKey:    objKey,
			ArchiveBytes: compSize,
			FileCount:    sk.FileCount,
		})
	}

	if opts.DryRun || len(changedEntries) == 0 {
		return results, nil
	}

	// Lightweight optimistic ETag merge check in case another client updated index.yaml concurrently
	if baseETag != "" {
		if headMeta, err := s.Store.Head(ctx, s.indexKey()); err == nil && headMeta.ETag != "" && headMeta.ETag != baseETag {
			if latestIdx, _, reloadErr := s.loadOrInitIndex(ctx); reloadErr == nil {
				for k, v := range changedEntries {
					latestIdx.Skills[k] = v
				}
				idx = latestIdx
			}
		}
	}

	idx.APIVersion = IndexAPIVersion
	idx.Generated = time.Now().UTC()
	if err := s.putYAMLIndex(ctx, idx); err != nil {
		return nil, err
	}

	return results, nil
}

// GetIndex retrieves `<prefix>/index.yaml`. If missing, attempts to auto-rebuild from existing `packages/*.tgz`.
func (s *Service) GetIndex(ctx context.Context) (*IndexFile, error) {
	idx, found, err := s.fetchIndex(ctx)
	if err != nil {
		return nil, err
	}
	if found {
		return idx, nil
	}
	return s.scanPackagesWithoutSaving(ctx)
}

// Reindex scans all `<prefix>/packages/*.tgz` objects, inspects each archive, and writes a fresh `<prefix>/index.yaml`.
func (s *Service) Reindex(ctx context.Context) (*IndexFile, error) {
	idx, err := s.scanPackagesWithoutSaving(ctx)
	if err != nil {
		return nil, err
	}
	idx.Generated = time.Now().UTC()
	if err := s.putYAMLIndex(ctx, idx); err != nil {
		return nil, err
	}
	return idx, nil
}

func (s *Service) scanPackagesWithoutSaving(ctx context.Context) (*IndexFile, error) {
	pkgPrefix := storage.JoinKey(s.Prefix, "packages") + "/"
	objs, err := s.Store.List(ctx, pkgPrefix)
	if err != nil {
		return nil, err
	}
	idx := &IndexFile{
		APIVersion: IndexAPIVersion,
		Generated:  time.Now().UTC(),
		Skills:     make(map[string]IndexEntry),
	}
	for _, obj := range objs {
		if !strings.HasSuffix(obj.Key, ".tgz") {
			continue
		}
		baseFile := path.Base(obj.Key)
		fallbackName := strings.TrimSuffix(baseFile, ".tgz")

		rc, meta, err := s.Store.Get(ctx, obj.Key)
		if err != nil {
			continue
		}
		archMeta, inspectErr := skill.InspectArchive(rc, fallbackName)
		_ = rc.Close()
		if inspectErr != nil {
			continue
		}

		updatedAt := obj.LastModified.UTC()
		if updatedAt.IsZero() && meta != nil && !meta.LastModified.IsZero() {
			updatedAt = meta.LastModified.UTC()
		}
		if updatedAt.IsZero() {
			updatedAt = time.Now().UTC()
		}

		relURL := strings.TrimPrefix(obj.Key, s.Prefix+"/")
		idx.Skills[archMeta.Name] = IndexEntry{
			Name:        archMeta.Name,
			Description: archMeta.Description,
			TreeHash:    archMeta.TreeHash,
			Digest:      archMeta.Digest,
			Size:        archMeta.Size,
			FileCount:   archMeta.FileCount,
			Updated:     updatedAt,
			URL:         relURL,
		}
	}
	return idx, nil
}

// InstallOptions controls local installation scope and agent mounting.
type InstallOptions struct {
	Global      bool
	BaseDir     string // Home dir if Global=true, project dir otherwise
	Agents      []agent.Spec
	InstallMode string // "symlink" | "copy"
}

// InstallResult summarizes a completed skill installation.
type InstallResult struct {
	Name         string
	TreeHash     string
	Digest       string
	CanonicalDir string
	MountedDirs  []string
	InstallMode  string
}

// Install downloads `<name>.tgz` via `index.yaml` and mounts it to Canonical + target Agents.
func (s *Service) Install(ctx context.Context, skillName string, opts InstallOptions) (*InstallResult, error) {
	idx, err := s.GetIndex(ctx)
	if err != nil {
		return nil, err
	}
	return s.InstallFromIndex(ctx, idx, skillName, opts)
}

// InstallFromIndex installs a skill using an already-fetched IndexFile (avoids N index fetches during batch installs).
func (s *Service) InstallFromIndex(ctx context.Context, idx *IndexFile, skillName string, opts InstallOptions) (*InstallResult, error) {
	name := strings.TrimSpace(skillName)
	if err := skill.ValidateName(name); err != nil {
		return nil, err
	}

	entry, ok := idx.Skills[name]
	if !ok {
		return nil, fmt.Errorf("skill %q not found in remote %s/%s index.yaml", name, s.Store.Name(), s.BucketName)
	}

	relURL := entry.URL
	if relURL == "" {
		relURL = s.packageRelURL(name)
	}
	objKey, err := s.resolveObjectKey(relURL)
	if err != nil {
		return nil, err
	}

	rc, _, err := s.Store.Get(ctx, objKey)
	if err != nil {
		return nil, fmt.Errorf("download package %q: %w", objKey, err)
	}
	defer rc.Close()

	canonicalDir := filepath.Join(agent.CanonicalSkillsDir(opts.BaseDir), name)
	if err := skill.ExtractTarGzAtomic(rc, canonicalDir, entry.Digest, entry.TreeHash); err != nil {
		return nil, fmt.Errorf("extract skill %q: %w", name, err)
	}

	mode := normalizeMode(opts.InstallMode)
	mounted, agentIDs, err := mountToAgents(canonicalDir, name, opts.Global, opts.BaseDir, opts.Agents, mode)
	if err != nil {
		return nil, err
	}

	lockPath := lockfile.ResolvePath(opts.Global, opts.BaseDir)
	lf, err := lockfile.Load(lockPath)
	if err != nil {
		return nil, fmt.Errorf("load lockfile: %w", err)
	}
	now := time.Now().UTC()
	installedAt := now
	if prev, exists := lf.Skills[name]; exists && !prev.InstalledAt.IsZero() {
		installedAt = prev.InstalledAt
	}
	lf.Skills[name] = lockfile.Entry{
		Name:        name,
		TreeHash:    entry.TreeHash,
		Digest:      entry.Digest,
		PackageURL:  relURL,
		Profile:     s.ProfileName,
		Provider:    s.Store.Name(),
		Bucket:      s.BucketName,
		InstallMode: mode,
		Agents:      agentIDs,
		InstalledAt: installedAt,
		UpdatedAt:   now,
	}
	if err := lockfile.Save(lockPath, lf); err != nil {
		return nil, fmt.Errorf("save lockfile: %w", err)
	}

	return &InstallResult{
		Name:         name,
		TreeHash:     entry.TreeHash,
		Digest:       entry.Digest,
		CanonicalDir: canonicalDir,
		MountedDirs:  mounted,
		InstallMode:  mode,
	}, nil
}

// UpdateStatus describes the comparison between local lockfile and remote `index.yaml`.
type UpdateStatus struct {
	Name          string
	LocalHash     string
	RemoteHash    string
	RemoteUpdated time.Time
	NeedsUpdate   bool
	Updated       bool
	MissingRemote bool
}

// Update fetches remote `index.yaml` once, compares `TreeHash` against local lockfile, and updates changed skills.
func (s *Service) Update(ctx context.Context, filterNames []string, global bool, baseDir string, checkOnly bool) ([]UpdateStatus, error) {
	lockPath := lockfile.ResolvePath(global, baseDir)
	lf, err := lockfile.Load(lockPath)
	if err != nil {
		return nil, err
	}
	if len(lf.Skills) == 0 {
		return nil, nil
	}

	idx, err := s.GetIndex(ctx)
	if err != nil {
		return nil, err
	}

	filter := make(map[string]bool)
	for _, n := range filterNames {
		t := strings.TrimSpace(n)
		if t != "" {
			filter[t] = true
		}
	}

	names := make([]string, 0, len(lf.Skills))
	for name := range lf.Skills {
		if len(filter) > 0 && !filter[name] {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)

	if len(filter) > 0 && len(names) == 0 {
		return nil, fmt.Errorf("none of %v are installed in %s", filterNames, lockPath)
	}

	var statuses []UpdateStatus
	for _, name := range names {
		entry := lf.Skills[name]
		remoteItem, ok := idx.Skills[name]
		if !ok {
			statuses = append(statuses, UpdateStatus{
				Name:          name,
				LocalHash:     entry.TreeHash,
				MissingRemote: true,
			})
			continue
		}

		needs := !strings.EqualFold(entry.TreeHash, remoteItem.TreeHash)
		st := UpdateStatus{
			Name:          name,
			LocalHash:     entry.TreeHash,
			RemoteHash:    remoteItem.TreeHash,
			RemoteUpdated: remoteItem.Updated,
			NeedsUpdate:   needs,
		}

		if needs && !checkOnly {
			specs, err := agent.Resolve(entry.Agents)
			if err != nil {
				return nil, err
			}
			_, err = s.InstallFromIndex(ctx, idx, name, InstallOptions{
				Global:      global,
				BaseDir:     baseDir,
				Agents:      specs,
				InstallMode: entry.InstallMode,
			})
			if err != nil {
				return nil, fmt.Errorf("update %q: %w", name, err)
			}
			st.Updated = true
		}
		statuses = append(statuses, st)
	}
	return statuses, nil
}

// Remove uninstalls a skill from canonical storage, target agent directories, and the lockfile.
func Remove(skillName string, global bool, baseDir string) ([]string, error) {
	if err := skill.ValidateName(skillName); err != nil {
		return nil, err
	}
	lockPath := lockfile.ResolvePath(global, baseDir)
	lf, err := lockfile.Load(lockPath)
	if err != nil {
		return nil, err
	}

	var removedPaths []string
	if entry, ok := lf.Skills[skillName]; ok {
		specs, _ := agent.Resolve(entry.Agents)
		for _, sp := range specs {
			p := filepath.Join(sp.TargetDir(global, baseDir), skillName)
			if _, statErr := os.Lstat(p); statErr == nil {
				if err := os.RemoveAll(p); err != nil {
					return removedPaths, err
				}
				removedPaths = append(removedPaths, p)
			}
		}
		delete(lf.Skills, skillName)
		if err := lockfile.Save(lockPath, lf); err != nil {
			return removedPaths, err
		}
	}

	canonical := filepath.Join(agent.CanonicalSkillsDir(baseDir), skillName)
	if _, statErr := os.Lstat(canonical); statErr == nil {
		if err := os.RemoveAll(canonical); err != nil {
			return removedPaths, err
		}
		removedPaths = append(removedPaths, canonical)
	}
	return removedPaths, nil
}

func mountToAgents(canonicalDir, skillName string, global bool, baseDir string, agents []agent.Spec, mode string) ([]string, []string, error) {
	absCanonical, err := filepath.Abs(canonicalDir)
	if err != nil {
		return nil, nil, err
	}

	var mounted []string
	var ids []string
	seenID := make(map[string]bool)

	for _, sp := range agents {
		if seenID[sp.ID] {
			continue
		}
		seenID[sp.ID] = true
		ids = append(ids, sp.ID)

		targetRoot := sp.TargetDir(global, baseDir)
		targetSkillDir := filepath.Join(targetRoot, skillName)
		absTarget, err := filepath.Abs(targetSkillDir)
		if err != nil {
			return nil, nil, err
		}
		if absTarget == absCanonical {
			continue
		}

		if err := os.MkdirAll(targetRoot, 0o755); err != nil {
			return nil, nil, fmt.Errorf("mkdir agent dir %q: %w", targetRoot, err)
		}

		if mode == "copy" {
			if err := skill.CopyDirAtomic(absCanonical, absTarget); err != nil {
				return nil, nil, fmt.Errorf("copy skill to %q: %w", absTarget, err)
			}
			mounted = append(mounted, absTarget)
			continue
		}

		linkTarget := absCanonical
		if !global {
			if rel, relErr := filepath.Rel(filepath.Dir(absTarget), absCanonical); relErr == nil {
				linkTarget = rel
			}
		}
		if err := atomicSymlink(linkTarget, absTarget); err != nil {
			if copyErr := skill.CopyDirAtomic(absCanonical, absTarget); copyErr != nil {
				return nil, nil, fmt.Errorf("symlink %q failed (%v) and copy fallback failed: %w", absTarget, err, copyErr)
			}
		}
		mounted = append(mounted, absTarget)
	}
	sort.Strings(ids)
	return mounted, ids, nil
}

func atomicSymlink(target, linkPath string) error {
	if info, err := os.Lstat(linkPath); err == nil {
		if info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			if err := os.RemoveAll(linkPath); err != nil {
				return err
			}
		}
	}
	tmpLink := linkPath + fmt.Sprintf(".tmp-%d", time.Now().UnixNano())
	_ = os.Remove(tmpLink)
	if err := os.Symlink(target, tmpLink); err != nil {
		return err
	}
	if err := os.Rename(tmpLink, linkPath); err != nil {
		_ = os.Remove(tmpLink)
		return err
	}
	return nil
}

func normalizeMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), "copy") {
		return "copy"
	}
	return "symlink"
}

func (s *Service) loadOrInitIndex(ctx context.Context) (*IndexFile, string, error) {
	rc, meta, err := s.Store.Get(ctx, s.indexKey())
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return &IndexFile{
				APIVersion: IndexAPIVersion,
				Generated:  time.Now().UTC(),
				Skills:     make(map[string]IndexEntry),
			}, "", nil
		}
		return nil, "", err
	}
	defer rc.Close()

	data, err := io.ReadAll(rc)
	if err != nil {
		return nil, "", err
	}
	var idx IndexFile
	if err := yaml.Unmarshal(data, &idx); err != nil {
		return nil, "", fmt.Errorf("parse remote index.yaml: %w", err)
	}
	if idx.APIVersion == "" {
		idx.APIVersion = IndexAPIVersion
	}
	if idx.Skills == nil {
		idx.Skills = make(map[string]IndexEntry)
	}
	var etag string
	if meta != nil {
		etag = meta.ETag
	}
	return &idx, etag, nil
}

func (s *Service) fetchIndex(ctx context.Context) (*IndexFile, bool, error) {
	idx, etag, err := s.loadOrInitIndex(ctx)
	if err != nil {
		return nil, false, err
	}
	if etag == "" && len(idx.Skills) == 0 {
		if _, headErr := s.Store.Head(ctx, s.indexKey()); errors.Is(headErr, storage.ErrNotFound) {
			return nil, false, nil
		}
	}
	return idx, true, nil
}

func (s *Service) putYAMLIndex(ctx context.Context, idx *IndexFile) error {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(idx); err != nil {
		_ = enc.Close()
		return fmt.Errorf("encode index.yaml: %w", err)
	}
	if err := enc.Close(); err != nil {
		return fmt.Errorf("close index.yaml encoder: %w", err)
	}
	raw := buf.Bytes()
	return s.Store.Put(ctx, s.indexKey(), bytes.NewReader(raw), int64(len(raw)), "application/x-yaml")
}
