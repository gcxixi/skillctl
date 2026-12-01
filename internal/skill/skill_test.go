package skill_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gcxixi/skillctl/internal/agent"
	"github.com/gcxixi/skillctl/internal/skill"
)

func TestDeterministicPackInspectAndExtractPreservesPermissions(t *testing.T) {
	srcDir := t.TempDir()

	skillMD := "---\nname: demo-skill\ndescription: Demo test skill\n---\n# Demo\n"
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
	if sk.Name != "demo-skill" || sk.FileCount != 2 {
		t.Fatalf("unexpected inspected skill: %+v", sk)
	}

	var buf1, buf2 bytes.Buffer
	digest1, n1, err := skill.PackDeterministicTarGz(srcDir, &buf1)
	if err != nil {
		t.Fatalf("Pack 1 failed: %v", err)
	}
	digest2, n2, err := skill.PackDeterministicTarGz(srcDir, &buf2)
	if err != nil {
		t.Fatalf("Pack 2 failed: %v", err)
	}
	if !strings.HasPrefix(digest1, "sha256:") || digest1 != digest2 || n1 != n2 || !bytes.Equal(buf1.Bytes(), buf2.Bytes()) {
		t.Fatalf("expected deterministic archive bytes, got digest1=%s digest2=%s", digest1, digest2)
	}

	archMeta, err := skill.InspectArchive(bytes.NewReader(buf1.Bytes()), "fallback")
	if err != nil {
		t.Fatalf("InspectArchive failed: %v", err)
	}
	if archMeta.Name != "demo-skill" || archMeta.TreeHash != sk.TreeHash || archMeta.Digest != digest1 {
		t.Fatalf("InspectArchive mismatch: %+v", archMeta)
	}

	destDir := filepath.Join(t.TempDir(), "installed", "demo-skill")
	if err := skill.ExtractTarGzAtomic(bytes.NewReader(buf1.Bytes()), destDir, digest1, sk.TreeHash); err != nil {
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

	if err := skill.ExtractTarGzAtomic(bytes.NewReader(buf1.Bytes()), destDir, "sha256:0000", sk.TreeHash); err == nil {
		t.Fatal("expected digest mismatch error, got nil")
	}
}

func TestStrictIntegrityValidationRejectsMalformedSkills(t *testing.T) {
	// 1. Directory without SKILL.md
	emptyDir := t.TempDir()
	if _, err := skill.InspectDir(emptyDir); err == nil || !strings.Contains(err.Error(), "missing required SKILL.md") {
		t.Fatalf("expected missing SKILL.md error, got: %v", err)
	}

	// 2. Wrong filename casing (`skill.md` instead of `SKILL.md`)
	wrongCaseDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(wrongCaseDir, "skill.md"), []byte("---\nname: bad\ndescription: bad\n---\nbody"), 0o644)
	if _, err := skill.InspectDir(wrongCaseDir); err == nil || !strings.Contains(err.Error(), "must be uppercase \"SKILL.md\"") {
		t.Fatalf("expected case-sensitive SKILL.md error, got: %v", err)
	}

	// 3. Collection root without root SKILL.md (must instruct user to pass --all or --skill)
	collectionRoot := t.TempDir()
	subSkill := filepath.Join(collectionRoot, "skills", "sub-one")
	_ = os.MkdirAll(subSkill, 0o755)
	_ = os.WriteFile(filepath.Join(subSkill, "SKILL.md"), []byte("---\nname: sub-one\ndescription: valid sub skill\n---\n# Sub"), 0o644)
	if _, err := skill.InspectDir(collectionRoot); err == nil || !strings.Contains(err.Error(), "not a single skill") {
		t.Fatalf("expected collection root hint error, got: %v", err)
	}

	// 4. Missing frontmatter or missing required fields (`name` / `description`)
	for _, content := range []string{
		"",
		"# Plain markdown without YAML frontmatter\n",
		"---\nname: only-name\n---\n# Missing description\n",
		"---\ndescription: only description\n---\n# Missing name\n",
	} {
		badDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(badDir, "SKILL.md"), []byte(content), 0o644)
		if _, err := skill.InspectDir(badDir); err == nil {
			t.Fatalf("expected strict validation failure for content %q, got nil", content)
		}
	}

	// 5. Broken symlink inside skill directory must be rejected
	brokenLinkDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(brokenLinkDir, "SKILL.md"), []byte("---\nname: broken\ndescription: has broken symlink\n---\n# Broken"), 0o644)
	_ = os.Symlink("/nonexistent/missing-script.sh", filepath.Join(brokenLinkDir, "bad.sh"))
	if _, err := skill.InspectDir(brokenLinkDir); err == nil || !strings.Contains(err.Error(), "broken symlink") {
		t.Fatalf("expected broken symlink rejection, got: %v", err)
	}
}

func TestScanAgentSkillsAndResolveFromAgent(t *testing.T) {
	fakeHome := t.TempDir()

	// Canonical skill in ~/.agents/skills/net-audit
	canonicalDir := filepath.Join(fakeHome, ".agents", "skills", "net-audit")
	if err := os.MkdirAll(canonicalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(canonicalDir, "SKILL.md"), []byte("---\nname: net-audit\ndescription: Network auditing workflow\n---\n# Net Audit\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Symlink into Claude (~/.claude/skills/net-audit) and Pi (~/.pi/agent/skills/net-audit)
	claudeSkills := filepath.Join(fakeHome, ".claude", "skills")
	piSkills := filepath.Join(fakeHome, ".pi", "agent", "skills")
	agySkills := filepath.Join(fakeHome, ".gemini", "config", "skills")
	_ = os.MkdirAll(claudeSkills, 0o755)
	_ = os.MkdirAll(piSkills, 0o755)
	_ = os.MkdirAll(agySkills, 0o755)

	if err := os.Symlink(canonicalDir, filepath.Join(claudeSkills, "net-audit")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(canonicalDir, filepath.Join(piSkills, "net-audit")); err != nil {
		t.Fatal(err)
	}

	// Put a malformed folder (missing SKILL.md) inside Antigravity skills dir
	badFolder := filepath.Join(agySkills, "raw-git-repo")
	_ = os.MkdirAll(badFolder, 0o755)
	_ = os.WriteFile(filepath.Join(badFolder, "README.md"), []byte("# Not a skill"), 0o644)

	// Scan all global agents
	items, err := skill.ScanAgentSkills(skill.ScanOptions{
		IncludeGlobal: true,
		HomeDir:       fakeHome,
	})
	if err != nil {
		t.Fatalf("ScanAgentSkills failed: %v", err)
	}

	validFound := 0
	invalidFound := 0
	for _, it := range items {
		if it.Valid {
			validFound++
		} else {
			invalidFound++
		}
	}
	if validFound != 3 || invalidFound != 1 {
		t.Fatalf("expected 3 valid (claude, pi, universal) and 1 invalid (antigravity), got valid=%d invalid=%d", validFound, invalidFound)
	}

	// Resolve specific skill from symlinked Claude agent for upload
	claudeSpec, err := agent.Resolve([]string{"claude"})
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := skill.ResolveFromAgent(claudeSpec[0], true, fakeHome, []string{"net-audit"}, false)
	if err != nil || len(resolved) != 1 || resolved[0].Name != "net-audit" {
		t.Fatalf("ResolveFromAgent claude/net-audit failed: res=%+v err=%v", resolved, err)
	}

	// Resolving invalid folder from Antigravity must fail integrity check
	agySpec, err := agent.Resolve([]string{"antigravity"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := skill.ResolveFromAgent(agySpec[0], true, fakeHome, []string{"raw-git-repo"}, false); err == nil {
		t.Fatal("expected integrity check failure when uploading malformed folder from agent")
	}
}

func TestExtractRejectsPathTraversal(t *testing.T) {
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
	if err := skill.ExtractTarGzAtomic(bytes.NewReader(buf.Bytes()), destDir, "", ""); err == nil {
		t.Fatal("expected path traversal tar entry to be rejected, got nil")
	}
}
