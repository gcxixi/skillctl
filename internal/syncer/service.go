package syncer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gcxixi/skillctl/internal/agent"
	"github.com/gcxixi/skillctl/internal/lockfile"
	"github.com/gcxixi/skillctl/internal/skill"
	"github.com/gcxixi/skillctl/internal/storage"
)

// ReleaseRecord stores metadata for a specific uploaded version of a skill.
type ReleaseRecord struct {
	Version       string    `json:"version"`
	TreeHash      string    `json:"treeHash"`
	ArchiveSHA256 string    `json:"archiveSha256"`
	BlobKey       string    `json:"blobKey"`
	Size          int64     `json:"size"`
	FileCount     int       `json:"fileCount"`
	UploadedAt    time.Time `json:"uploadedAt"`
}

// SkillManifest represents `<prefix>/packages/<name>/manifest.json`.
type SkillManifest struct {
	Name          string                   `json:"name"`
	Description   string                   `json:"description,omitempty"`
	LatestVersion string                   `json:"latestVersion"`
	LatestHash    string                   `json:"latestHash"`
	UpdatedAt     time.Time                `json:"updatedAt"`
	Versions      map[string]ReleaseRecord `json:"versions"`
}

// IndexItem summarizes a skill in the top-level `<prefix>/index.json`.
type IndexItem struct {
	Name          string    `json:"name"`
	Description   string    `json:"description,omitempty"`
	LatestVersion string    `json:"latestVersion"`
	LatestHash    string    `json:"latestHash"`
	BlobKey       string    `json:"blobKey"`
	Size          int64     `json:"size"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// RegistryIndex represents `<prefix>/index.json`.
type RegistryIndex struct {
	Version   int                  `json:"version"`
	UpdatedAt time.Time            `json:"updatedAt"`
	Skills    map[string]IndexItem `json:"skills"`
}

// Service coordinates remote object storage operations and local multi-agent installations.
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
	return storage.JoinKey(s.Prefix, "index.json")
}

func (s *Service) manifestKey(skillName string) string {
	return storage.JoinKey(s.Prefix, "packages", skillName, "manifest.json")
}

func (s *Service) blobKey(skillName, treeHash string) string {
	return storage.JoinKey(s.Prefix, "packages", skillName, "blobs", "sha256-"+treeHash+".tar.gz")
}

// UploadOptions configures skill upload behavior.
type UploadOptions struct {
	Tag    string
	Force  bool
	DryRun bool
}

// UploadResult reports the outcome of uploading one skill.
type UploadResult struct {
	Name         string
	Version      string
	TreeHash     string
	BlobKey      string
	ArchiveBytes int64
	FileCount    int
	Skipped      bool
	DryRun       bool
}

// Upload packages and uploads a LocalSkill to remote storage, updating manifest.json and index.json.
func (s *Service) Upload(ctx context.Context, sk *skill.LocalSkill, opts UploadOptions) (*UploadResult, error) {
	version := strings.TrimSpace(opts.Tag)
	if version == "" {
		version = sk.Version
	}
	if version == "" {
		version = "rev-" + sk.TreeHash[:12]
	}

	var buf bytes.Buffer
	archiveSHA, compSize, err := skill.PackDeterministicTarGz(sk.Dir, &buf)
	if err != nil {
		return nil, fmt.Errorf("pack skill %q: %w", sk.Name, err)
	}
	blobKey := s.blobKey(sk.Name, sk.TreeHash)

	if opts.DryRun {
		return &UploadResult{
			Name:         sk.Name,
			Version:      version,
			TreeHash:     sk.TreeHash,
			BlobKey:      blobKey,
			ArchiveBytes: compSize,
			FileCount:    sk.FileCount,
			DryRun:       true,
		}, nil
	}

	manifest, err := s.GetManifest(ctx, sk.Name)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return nil, err
	}
	if manifest == nil {
		manifest = &SkillManifest{
			Name:     sk.Name,
			Versions: make(map[string]ReleaseRecord),
		}
	}

	// Idempotent skip if latest hash and version already match and blob exists
	if !opts.Force && manifest.LatestHash == sk.TreeHash && (opts.Tag == "" || manifest.LatestVersion == version) {
		if _, headErr := s.Store.Head(ctx, blobKey); headErr == nil {
			return &UploadResult{
				Name:         sk.Name,
				Version:      manifest.LatestVersion,
				TreeHash:     sk.TreeHash,
				BlobKey:      blobKey,
				ArchiveBytes: compSize,
				FileCount:    sk.FileCount,
				Skipped:      true,
			}, nil
		}
	}

	// Upload blob if not already present or if --force is requested
	needBlobPut := opts.Force
	if !needBlobPut {
		if _, headErr := s.Store.Head(ctx, blobKey); errors.Is(headErr, storage.ErrNotFound) {
			needBlobPut = true
		} else if headErr != nil {
			return nil, headErr
		}
	}
	if needBlobPut {
		if err := s.Store.Put(ctx, blobKey, bytes.NewReader(buf.Bytes()), compSize, "application/gzip"); err != nil {
			return nil, err
		}
	}

	now := time.Now().UTC()
	rec := ReleaseRecord{
		Version:       version,
		TreeHash:      sk.TreeHash,
		ArchiveSHA256: archiveSHA,
		BlobKey:       blobKey,
		Size:          compSize,
		FileCount:     sk.FileCount,
		UploadedAt:    now,
	}
	if manifest.Versions == nil {
		manifest.Versions = make(map[string]ReleaseRecord)
	}
	manifest.Name = sk.Name
	manifest.Description = sk.Description
	manifest.LatestVersion = version
	manifest.LatestHash = sk.TreeHash
	manifest.UpdatedAt = now
	manifest.Versions[version] = rec

	if err := s.putJSON(ctx, s.manifestKey(sk.Name), manifest); err != nil {
		return nil, err
	}

	if err := s.upsertIndexItem(ctx, IndexItem{
		Name:          sk.Name,
		Description:   sk.Description,
		LatestVersion: version,
		LatestHash:    sk.TreeHash,
		BlobKey:       blobKey,
		Size:          compSize,
		UpdatedAt:     now,
	}); err != nil {
		return nil, err
	}

	return &UploadResult{
		Name:         sk.Name,
		Version:      version,
		TreeHash:     sk.TreeHash,
		BlobKey:      blobKey,
		ArchiveBytes: compSize,
		FileCount:    sk.FileCount,
	}, nil
}

// GetIndex fetches `<prefix>/index.json`, automatically rebuilding from package manifests if missing.
func (s *Service) GetIndex(ctx context.Context) (*RegistryIndex, error) {
	var idx RegistryIndex
	err := s.getJSON(ctx, s.indexKey(), &idx)
	if err == nil {
		if idx.Skills == nil {
			idx.Skills = make(map[string]IndexItem)
		}
		return &idx, nil
	}
	if !errors.Is(err, storage.ErrNotFound) {
		return nil, err
	}

	// Fallback: discover any existing package manifests
	return s.RebuildIndex(ctx)
}

// RebuildIndex scans `<prefix>/packages/*/manifest.json` and reconstructs index.json.
func (s *Service) RebuildIndex(ctx context.Context) (*RegistryIndex, error) {
	pkgPrefix := storage.JoinKey(s.Prefix, "packages") + "/"
	objs, err := s.Store.List(ctx, pkgPrefix)
	if err != nil {
		return nil, err
	}
	idx := &RegistryIndex{
		Version:   1,
		UpdatedAt: time.Now().UTC(),
		Skills:    make(map[string]IndexItem),
	}
	for _, obj := range objs {
		if !strings.HasSuffix(obj.Key, "/manifest.json") {
			continue
		}
		var m SkillManifest
		if err := s.getJSON(ctx, obj.Key, &m); err != nil {
			continue
		}
		rec, ok := m.Versions[m.LatestVersion]
		if !ok {
			continue
		}
		idx.Skills[m.Name] = IndexItem{
			Name:          m.Name,
			Description:   m.Description,
			LatestVersion: m.LatestVersion,
			LatestHash:    m.LatestHash,
			BlobKey:       rec.BlobKey,
			Size:          rec.Size,
			UpdatedAt:     m.UpdatedAt,
		}
	}
	return idx, nil
}

// GetManifest retrieves `<prefix>/packages/<name>/manifest.json`.
func (s *Service) GetManifest(ctx context.Context, skillName string) (*SkillManifest, error) {
	if err := skill.ValidateName(skillName); err != nil {
		return nil, err
	}
	var m SkillManifest
	if err := s.getJSON(ctx, s.manifestKey(skillName), &m); err != nil {
		return nil, err
	}
	if m.Versions == nil {
		m.Versions = make(map[string]ReleaseRecord)
	}
	return &m, nil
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
	Version      string
	TreeHash     string
	CanonicalDir string
	MountedDirs  []string
	InstallMode  string
}

// ParseSkillRef splits "my-skill@v1.0.0" into ("my-skill", "v1.0.0").
func ParseSkillRef(ref string) (name string, version string) {
	ref = strings.TrimSpace(ref)
	if at := strings.LastIndex(ref, "@"); at > 0 {
		return ref[:at], ref[at+1:]
	}
	return ref, ""
}

// Install downloads a skill (latest or pinned @version) from storage and mounts it to Canonical + target Agents.
func (s *Service) Install(ctx context.Context, skillRef string, opts InstallOptions) (*InstallResult, error) {
	name, reqVersion := ParseSkillRef(skillRef)
	if err := skill.ValidateName(name); err != nil {
		return nil, err
	}

	manifest, err := s.GetManifest(ctx, name)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return nil, fmt.Errorf("skill %q not found in remote %s/%s", name, s.Store.Name(), s.BucketName)
		}
		return nil, err
	}

	targetVer := reqVersion
	if targetVer == "" {
		targetVer = manifest.LatestVersion
	}
	rec, ok := manifest.Versions[targetVer]
	if !ok {
		return nil, fmt.Errorf("version %q of skill %q not found (latest: %s)", targetVer, name, manifest.LatestVersion)
	}

	rc, _, err := s.Store.Get(ctx, rec.BlobKey)
	if err != nil {
		return nil, fmt.Errorf("download blob %q: %w", rec.BlobKey, err)
	}
	defer rc.Close()

	canonicalDir := filepath.Join(agent.CanonicalSkillsDir(opts.BaseDir), name)
	if err := skill.ExtractTarGzAtomic(rc, canonicalDir, rec.TreeHash); err != nil {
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
		Version:     rec.Version,
		TreeHash:    rec.TreeHash,
		BlobKey:     rec.BlobKey,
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
		Version:      rec.Version,
		TreeHash:     rec.TreeHash,
		CanonicalDir: canonicalDir,
		MountedDirs:  mounted,
		InstallMode:  mode,
	}, nil
}

// UpdateStatus describes the comparison between local lockfile and remote latest version.
type UpdateStatus struct {
	Name          string
	LocalVersion  string
	RemoteVersion string
	LocalHash     string
	RemoteHash    string
	NeedsUpdate   bool
	Updated       bool
	MissingRemote bool
}

// Update checks installed skills against remote index.json and updates outdated ones unless checkOnly is true.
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
				LocalVersion:  entry.Version,
				LocalHash:     entry.TreeHash,
				MissingRemote: true,
			})
			continue
		}

		needs := !strings.EqualFold(entry.TreeHash, remoteItem.LatestHash)
		st := UpdateStatus{
			Name:          name,
			LocalVersion:  entry.Version,
			RemoteVersion: remoteItem.LatestVersion,
			LocalHash:     entry.TreeHash,
			RemoteHash:    remoteItem.LatestHash,
			NeedsUpdate:   needs,
		}

		if needs && !checkOnly {
			specs, err := agent.Resolve(entry.Agents)
			if err != nil {
				return nil, err
			}
			_, err = s.Install(ctx, name, InstallOptions{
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
		// Avoid self-linking when target resolves to canonical `.agents/skills/<name>`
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

		// Symlink mode (default)
		linkTarget := absCanonical
		if !global {
			if rel, relErr := filepath.Rel(filepath.Dir(absTarget), absCanonical); relErr == nil {
				linkTarget = rel
			}
		}
		if err := atomicSymlink(linkTarget, absTarget); err != nil {
			// Fallback to copy on platforms/filesystems disallowing symlinks (e.g. unprivileged Windows)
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
	// If existing entry is a real directory, remove it before placing symlink.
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

func (s *Service) upsertIndexItem(ctx context.Context, item IndexItem) error {
	idx, err := s.GetIndex(ctx)
	if err != nil {
		return err
	}
	if idx.Skills == nil {
		idx.Skills = make(map[string]IndexItem)
	}
	idx.Version = 1
	idx.UpdatedAt = time.Now().UTC()
	idx.Skills[item.Name] = item
	return s.putJSON(ctx, s.indexKey(), idx)
}

func (s *Service) putJSON(ctx context.Context, key string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return s.Store.Put(ctx, key, bytes.NewReader(data), int64(len(data)), "application/json")
}

func (s *Service) getJSON(ctx context.Context, key string, out any) error {
	rc, _, err := s.Store.Get(ctx, key)
	if err != nil {
		return err
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}
