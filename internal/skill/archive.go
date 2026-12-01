package skill

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const maxExtractFileBytes = 128 * 1024 * 1024 // 128 MiB per file safety ceiling

// ArchiveMetadata summarizes metadata extracted directly from a `.tgz` archive stream.
type ArchiveMetadata struct {
	Name        string
	Description string
	TreeHash    string
	Digest      string // "sha256:<hex>"
	Size        int64
	FileCount   int
}

// ComputeTreeHash calculates a deterministic SHA-256 over relative paths, executable bit, and file contents.
func ComputeTreeHash(skillDir string) (hashHex string, fileCount int, totalBytes int64, err error) {
	relPaths, err := WalkSkillFiles(skillDir)
	if err != nil {
		return "", 0, 0, err
	}
	rootHasher := sha256.New()
	for _, rel := range relPaths {
		full := filepath.Join(skillDir, filepath.FromSlash(rel))
		info, err := os.Stat(full)
		if err != nil {
			return "", 0, 0, err
		}
		mode := normalizedTarMode(info.Mode())
		fileSum, n, err := sha256File(full)
		if err != nil {
			return "", 0, 0, err
		}
		totalBytes += n
		fileCount++
		fmt.Fprintf(rootHasher, "%s\x00%04o\x00%d\x00%s\n", rel, mode, n, fileSum)
	}
	return hex.EncodeToString(rootHasher.Sum(nil)), fileCount, totalBytes, nil
}

// PackDeterministicTarGz writes a reproducible .tgz archive of skillDir into w,
// returning `sha256:<hex>` digest and compressed byte size.
func PackDeterministicTarGz(skillDir string, w io.Writer) (digest string, compressedSize int64, err error) {
	relPaths, err := WalkSkillFiles(skillDir)
	if err != nil {
		return "", 0, err
	}

	hasher := sha256.New()
	cw := &countingWriter{w: io.MultiWriter(w, hasher)}

	gz, err := gzip.NewWriterLevel(cw, gzip.BestCompression)
	if err != nil {
		return "", 0, err
	}
	gz.ModTime = time.Unix(0, 0).UTC()
	gz.Name = ""

	tw := tar.NewWriter(gz)
	epoch := time.Unix(0, 0).UTC()

	for _, rel := range relPaths {
		full := filepath.Join(skillDir, filepath.FromSlash(rel))
		info, err := os.Stat(full)
		if err != nil {
			_ = tw.Close()
			_ = gz.Close()
			return "", 0, err
		}

		hdr := &tar.Header{
			Typeflag: tar.TypeReg,
			Name:     rel,
			Size:     info.Size(),
			Mode:     normalizedTarMode(info.Mode()),
			ModTime:  epoch,
			Format:   tar.FormatPAX,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			_ = tw.Close()
			_ = gz.Close()
			return "", 0, err
		}

		f, err := os.Open(full)
		if err != nil {
			_ = tw.Close()
			_ = gz.Close()
			return "", 0, err
		}
		_, copyErr := io.Copy(tw, f)
		_ = f.Close()
		if copyErr != nil {
			_ = tw.Close()
			_ = gz.Close()
			return "", 0, copyErr
		}
	}

	if err := tw.Close(); err != nil {
		_ = gz.Close()
		return "", 0, err
	}
	if err := gz.Close(); err != nil {
		return "", 0, err
	}

	return "sha256:" + hex.EncodeToString(hasher.Sum(nil)), cw.n, nil
}

// ExtractTarGzAtomic safely extracts a .tgz stream into destDir using atomic staging & rollback,
// verifying both optional archive `expectedDigest` ("sha256:...") and `expectedTreeHash`.
func ExtractTarGzAtomic(r io.Reader, destDir string, expectedDigest string, expectedTreeHash string) error {
	parentDir := filepath.Dir(destDir)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return fmt.Errorf("mkdir parent %q: %w", parentDir, err)
	}

	stageDir, err := os.MkdirTemp(parentDir, ".skillctl-stage-*")
	if err != nil {
		return fmt.Errorf("create staging dir: %w", err)
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(stageDir)
		}
	}()

	archiveHasher := sha256.New()
	tee := io.TeeReader(r, archiveHasher)

	if err := extractIntoDir(tee, stageDir); err != nil {
		return err
	}
	// Drain any trailing gzip footer bytes so archiveHasher sees the entire stream.
	_, _ = io.Copy(io.Discard, tee)

	if expectedDigest != "" {
		gotDigest := "sha256:" + hex.EncodeToString(archiveHasher.Sum(nil))
		if !strings.EqualFold(gotDigest, normalizeDigest(expectedDigest)) {
			return fmt.Errorf("archive digest mismatch: expected %s, got %s", normalizeDigest(expectedDigest), gotDigest)
		}
	}

	if !fileExists(filepath.Join(stageDir, "SKILL.md")) {
		return errors.New("extracted archive does not contain root SKILL.md")
	}

	if expectedTreeHash != "" {
		gotHash, _, _, err := ComputeTreeHash(stageDir)
		if err != nil {
			return fmt.Errorf("verify extracted tree hash: %w", err)
		}
		if !strings.EqualFold(gotHash, expectedTreeHash) {
			return fmt.Errorf("integrity check failed: expected tree hash %s, got %s", expectedTreeHash, gotHash)
		}
	}

	if err := os.Chmod(stageDir, 0o755); err != nil {
		return err
	}

	return atomicReplaceDir(stageDir, destDir, &cleanupStage)
}

// InspectArchive reads a `.tgz` stream, extracts it to a temporary directory to compute
// its exact `TreeHash`, `Digest`, and `SKILL.md` frontmatter (used by `skillctl reindex`).
func InspectArchive(r io.Reader, fallbackName string) (*ArchiveMetadata, error) {
	tmpRoot, err := os.MkdirTemp("", "skillctl-reindex-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpRoot)

	var raw bytes.Buffer
	if _, err := io.Copy(&raw, r); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw.Bytes())
	digest := "sha256:" + hex.EncodeToString(sum[:])

	stageDir := filepath.Join(tmpRoot, "pkg")
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return nil, err
	}
	if err := extractIntoDir(bytes.NewReader(raw.Bytes()), stageDir); err != nil {
		return nil, err
	}

	skillMDPath := filepath.Join(stageDir, "SKILL.md")
	if !fileExists(skillMDPath) {
		return nil, errors.New("archive missing root SKILL.md")
	}
	fm, err := ParseSkillMDStrict(skillMDPath)
	if err != nil {
		return nil, err
	}
	name := fm.Name
	if name == "" {
		name = fallbackName
	}
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	treeHash, count, _, err := ComputeTreeHash(stageDir)
	if err != nil {
		return nil, err
	}

	return &ArchiveMetadata{
		Name:        name,
		Description: fm.Description,
		TreeHash:    treeHash,
		Digest:      digest,
		Size:        int64(raw.Len()),
		FileCount:   count,
	}, nil
}

// CopyDirAtomic copies srcDir to destDir atomically, preserving regular files and executable bits.
func CopyDirAtomic(srcDir, destDir string) error {
	parentDir := filepath.Dir(destDir)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return err
	}
	stageDir, err := os.MkdirTemp(parentDir, ".skillctl-copy-*")
	if err != nil {
		return err
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(stageDir)
		}
	}()

	relPaths, err := WalkSkillFiles(srcDir)
	if err != nil {
		return err
	}
	for _, rel := range relPaths {
		srcFile := filepath.Join(srcDir, filepath.FromSlash(rel))
		dstFile := filepath.Join(stageDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dstFile), 0o755); err != nil {
			return err
		}
		info, err := os.Stat(srcFile)
		if err != nil {
			return err
		}
		if err := copyFileWithMode(srcFile, dstFile, os.FileMode(normalizedTarMode(info.Mode()))); err != nil {
			return err
		}
	}
	if err := os.Chmod(stageDir, 0o755); err != nil {
		return err
	}
	return atomicReplaceDir(stageDir, destDir, &cleanupStage)
}

func normalizeDigest(d string) string {
	t := strings.TrimSpace(d)
	if t == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(t), "sha256:") {
		return "sha256:" + t[7:]
	}
	return "sha256:" + t
}

func atomicReplaceDir(stageDir, destDir string, cleanupStage *bool) error {
	if lstat, err := os.Lstat(destDir); err == nil {
		if lstat.Mode()&os.ModeSymlink != 0 {
			if err := os.Remove(destDir); err != nil {
				return fmt.Errorf("remove existing symlink %q: %w", destDir, err)
			}
			if err := os.Rename(stageDir, destDir); err != nil {
				return err
			}
			*cleanupStage = false
			return nil
		}

		backupDir := destDir + ".skillctl-bak-" + fmt.Sprintf("%d", time.Now().UnixNano())
		if err := os.Rename(destDir, backupDir); err != nil {
			return fmt.Errorf("backup existing dir %q: %w", destDir, err)
		}
		if err := os.Rename(stageDir, destDir); err != nil {
			_ = os.Rename(backupDir, destDir)
			return fmt.Errorf("replace dir %q: %w", destDir, err)
		}
		*cleanupStage = false
		_ = os.RemoveAll(backupDir)
		return nil
	}

	if err := os.Rename(stageDir, destDir); err != nil {
		return fmt.Errorf("move staged dir to %q: %w", destDir, err)
	}
	*cleanupStage = false
	return nil
}

func extractIntoDir(r io.Reader, stageDir string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("open gzip stream: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	absStage, err := filepath.Abs(stageDir)
	if err != nil {
		return err
	}

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read tar entry: %w", err)
		}

		cleanRel := filepath.Clean(filepath.FromSlash(hdr.Name))
		if cleanRel == "." || filepath.IsAbs(cleanRel) || strings.HasPrefix(cleanRel, "..") {
			return fmt.Errorf("unsafe tar path rejected: %q", hdr.Name)
		}
		target := filepath.Join(absStage, cleanRel)
		relCheck, err := filepath.Rel(absStage, target)
		if err != nil || strings.HasPrefix(relCheck, "..") {
			return fmt.Errorf("tar path escapes staging directory: %q", hdr.Name)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if hdr.Size > maxExtractFileBytes {
				return fmt.Errorf("file %q exceeds size limit (%d bytes)", hdr.Name, hdr.Size)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(0o644)
			if hdr.Mode&0o111 != 0 {
				mode = 0o755
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(f, io.LimitReader(tr, maxExtractFileBytes+1))
			closeErr := f.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		default:
		}
	}
	return nil
}

func normalizedTarMode(mode fs.FileMode) int64 {
	if mode&0o111 != 0 {
		return 0o755
	}
	return 0o644
}

func sha256File(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func copyFileWithMode(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}
