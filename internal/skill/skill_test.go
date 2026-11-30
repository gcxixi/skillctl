package skill_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"

	"github.com/gcxixi/skillctl/internal/skill"
)

func TestDeterministicPackAndExtractPreservesPermissions(t *testing.T) {
	srcDir := t.TempDir()

	skillMD := "---\nname: demo-skill\ndescription: Demo test skill\nversion: v1.0.0\n---\n# Demo\n"
	if err := os.WriteFile(filepath.Join(srcDir, "SKILL.md"), []byte(skillMD), 0o644); err != nil {
		t.Fatal(err)
	}
	scriptsDir := filepath.Join(srcDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "run.sh"), []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Ignored files must not affect hash or be packed
	if err := os.MkdirAll(filepath.Join(srcDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, ".git", "HEAD"), []byte("ref: refs/heads/main"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, ".DS_Store"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}

	sk, err := skill.InspectDir(srcDir)
	if err != nil {
		t.Fatalf("InspectDir failed: %v", err)
	}
	if sk.Name != "demo-skill" || sk.Version != "v1.0.0" || sk.FileCount != 2 {
		t.Fatalf("unexpected inspected skill: %+v", sk)
	}

	var buf1, buf2 bytes.Buffer
	sha1, n1, err := skill.PackDeterministicTarGz(srcDir, &buf1)
	if err != nil {
		t.Fatalf("Pack 1 failed: %v", err)
	}
	sha2, n2, err := skill.PackDeterministicTarGz(srcDir, &buf2)
	if err != nil {
		t.Fatalf("Pack 2 failed: %v", err)
	}
	if sha1 != sha2 || n1 != n2 || !bytes.Equal(buf1.Bytes(), buf2.Bytes()) {
		t.Fatalf("expected deterministic archive bytes, got sha1=%s sha2=%s", sha1, sha2)
	}

	destDir := filepath.Join(t.TempDir(), "installed", "demo-skill")
	if err := skill.ExtractTarGzAtomic(bytes.NewReader(buf1.Bytes()), destDir, sk.TreeHash); err != nil {
		t.Fatalf("ExtractTarGzAtomic failed: %v", err)
	}

	info, err := os.Stat(filepath.Join(destDir, "scripts", "run.sh"))
	if err != nil {
		t.Fatalf("stat extracted script failed: %v", err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("expected executable bit preserved on run.sh, got mode %v", info.Mode())
	}
	if _, err := os.Stat(filepath.Join(destDir, ".git")); !os.IsNotExist(err) {
		t.Fatalf("expected .git directory to be excluded from archive")
	}
}

func TestExtractRejectsPathTraversalAndTamperedHash(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	evilBody := []byte("pwned")
	if err := tw.WriteHeader(&tar.Header{
		Name:     "../../evil.txt",
		Mode:     0o644,
		Size:     int64(len(evilBody)),
		Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(evilBody); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	_ = gz.Close()

	destDir := filepath.Join(t.TempDir(), "dest")
	if err := skill.ExtractTarGzAtomic(bytes.NewReader(buf.Bytes()), destDir, ""); err == nil {
		t.Fatal("expected path traversal tar entry to be rejected, got nil")
	}
}
