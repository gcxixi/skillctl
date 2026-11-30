package syncer_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/gcxixi/skillctl/internal/agent"
	"github.com/gcxixi/skillctl/internal/skill"
	"github.com/gcxixi/skillctl/internal/storage/localfs"
	"github.com/gcxixi/skillctl/internal/syncer"
)

func TestFullLifecycleUploadInstallUpdateAndMultiAgentMount(t *testing.T) {
	ctx := context.Background()
	bucketDir := t.TempDir()
	store, err := localfs.New(bucketDir)
	if err != nil {
		t.Fatal(err)
	}
	svc := syncer.NewService(store, "skills", "test-prof", "local-bucket")

	// 1. Prepare a local skill repository with v1.0.0
	srcRepo := t.TempDir()
	skillDir := filepath.Join(srcRepo, "skills", "ops-helper")
	if err := os.MkdirAll(filepath.Join(skillDir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeSkillFiles := func(ver, body string) {
		md := "---\nname: ops-helper\ndescription: Ops automation skill\nversion: " + ver + "\n---\n" + body
		if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(md), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(skillDir, "scripts", "check.sh"), []byte("#!/bin/sh\necho "+ver+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeSkillFiles("v1.0.0", "Initial v1 instructions")

	discovered, err := skill.Discover(srcRepo, nil)
	if err != nil || len(discovered) != 1 {
		t.Fatalf("Discover failed: %v (%d)", err, len(discovered))
	}

	// 2. Upload v1.0.0
	up1, err := svc.Upload(ctx, discovered[0], syncer.UploadOptions{})
	if err != nil || up1.Skipped {
		t.Fatalf("Upload v1 failed: res=%+v err=%v", up1, err)
	}

	// 3. Re-uploading unchanged skill must be skipped idempotently
	upDup, err := svc.Upload(ctx, discovered[0], syncer.UploadOptions{})
	if err != nil || !upDup.Skipped {
		t.Fatalf("expected idempotent skip on duplicate upload, got res=%+v err=%v", upDup, err)
	}

	// 4. Install globally across Claude, Codex, Antigravity, Pi, and DSH
	fakeHome := t.TempDir()
	specs, err := agent.Resolve([]string{"claude", "codex", "antigravity", "pi", "dsh"})
	if err != nil {
		t.Fatalf("Resolve agents failed: %v", err)
	}

	instRes, err := svc.Install(ctx, "ops-helper", syncer.InstallOptions{
		Global:      true,
		BaseDir:     fakeHome,
		Agents:      specs,
		InstallMode: "symlink",
	})
	if err != nil {
		t.Fatalf("Install failed: %v", err)
	}
	if len(instRes.MountedDirs) != 5 {
		t.Fatalf("expected 5 agent mounts, got %d: %v", len(instRes.MountedDirs), instRes.MountedDirs)
	}

	// Verify exact global paths for Claude, Codex, Antigravity, Pi, and DSH
	expectedPaths := []string{
		filepath.Join(fakeHome, ".claude", "skills", "ops-helper", "SKILL.md"),
		filepath.Join(fakeHome, ".codex", "skills", "ops-helper", "SKILL.md"),
		filepath.Join(fakeHome, ".gemini", "config", "skills", "ops-helper", "SKILL.md"),
		filepath.Join(fakeHome, ".pi", "agent", "skills", "ops-helper", "SKILL.md"),
		filepath.Join(fakeHome, ".dsh", "skills", "ops-helper", "SKILL.md"),
	}
	for _, p := range expectedPaths {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected mounted SKILL.md at %s: %v", p, err)
		}
	}

	// 5. Mutate skill to v1.1.0 and upload
	writeSkillFiles("v1.1.0", "Updated v1.1 instructions")
	skV2, err := skill.InspectDir(skillDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Upload(ctx, skV2, syncer.UploadOptions{}); err != nil {
		t.Fatalf("Upload v1.1.0 failed: %v", err)
	}

	// 6. Check-only update must detect update without changing local files
	checkStatuses, err := svc.Update(ctx, nil, true, fakeHome, true)
	if err != nil || len(checkStatuses) != 1 || !checkStatuses[0].NeedsUpdate || checkStatuses[0].Updated {
		t.Fatalf("unexpected check-only status: %+v err=%v", checkStatuses, err)
	}

	// 7. Apply update and verify propagated content across symlinked agents (e.g. Pi & DSH)
	applyStatuses, err := svc.Update(ctx, nil, true, fakeHome, false)
	if err != nil || len(applyStatuses) != 1 || !applyStatuses[0].Updated {
		t.Fatalf("unexpected apply status: %+v err=%v", applyStatuses, err)
	}
	piMD, err := os.ReadFile(filepath.Join(fakeHome, ".pi", "agent", "skills", "ops-helper", "SKILL.md"))
	if err != nil || string(piMD) == "" {
		t.Fatalf("read updated Pi SKILL.md failed: %v", err)
	}
	if gotVer := applyStatuses[0].RemoteVersion; gotVer != "v1.1.0" {
		t.Fatalf("expected updated remote version v1.1.0, got %s", gotVer)
	}

	// 8. Pin historical version v1.0.0 installation
	pinRes, err := svc.Install(ctx, "ops-helper@v1.0.0", syncer.InstallOptions{
		Global:      true,
		BaseDir:     fakeHome,
		Agents:      specs,
		InstallMode: "symlink",
	})
	if err != nil || pinRes.Version != "v1.0.0" {
		t.Fatalf("pinned install failed: res=%+v err=%v", pinRes, err)
	}

	// 9. Remove cleans up canonical dir, all 5 agent symlinks, and lockfile
	removed, err := syncer.Remove("ops-helper", true, fakeHome)
	if err != nil || len(removed) != 6 {
		t.Fatalf("Remove expected 6 cleaned paths (5 agents + 1 canonical), got %d (%v) err=%v", len(removed), removed, err)
	}
}
