package syncer_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gcxixi/skillctl/internal/agent"
	"github.com/gcxixi/skillctl/internal/skill"
	"github.com/gcxixi/skillctl/internal/storage/localfs"
	"github.com/gcxixi/skillctl/internal/syncer"
)

func TestYAMLIndexLifecycleUploadInstallUpdateAndReindex(t *testing.T) {
	ctx := context.Background()
	bucketDir := t.TempDir()
	store, err := localfs.New(bucketDir)
	if err != nil {
		t.Fatal(err)
	}
	svc := syncer.NewService(store, "skills", "test-prof", "local-bucket")

	// 1. Prepare a local skill repository
	srcRepo := t.TempDir()
	skillDir := filepath.Join(srcRepo, "skills", "ops-helper")
	if err := os.MkdirAll(filepath.Join(skillDir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeSkillFiles := func(body string) {
		md := "---\nname: ops-helper\ndescription: Ops automation skill\n---\n" + body
		if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(md), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(skillDir, "scripts", "check.sh"), []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeSkillFiles("Initial instructions")

	discovered, err := skill.Discover(srcRepo, nil)
	if err != nil || len(discovered) != 1 {
		t.Fatalf("Discover failed: %v (%d)", err, len(discovered))
	}

	// 2. Upload creates `skills/packages/ops-helper.tgz` and `skills/index.yaml`
	up1, err := svc.Upload(ctx, discovered[0], syncer.UploadOptions{})
	if err != nil || up1.Skipped {
		t.Fatalf("Upload failed: res=%+v err=%v", up1, err)
	}
	if up1.ObjectKey != "skills/packages/ops-helper.tgz" {
		t.Fatalf("expected clean .tgz key, got %q", up1.ObjectKey)
	}

	rawYAML, err := os.ReadFile(filepath.Join(bucketDir, "skills", "index.yaml"))
	if err != nil {
		t.Fatalf("expected skills/index.yaml in bucket: %v", err)
	}
	if !strings.Contains(string(rawYAML), "apiVersion: v1") || !strings.Contains(string(rawYAML), "packages/ops-helper.tgz") {
		t.Fatalf("unexpected index.yaml content:\n%s", string(rawYAML))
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
		t.Fatalf("expected 5 agent mounts, got %d", len(instRes.MountedDirs))
	}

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

	// 5. Mutate skill content and overwrite `packages/ops-helper.tgz` + `index.yaml`
	writeSkillFiles("Updated instructions")
	skUpdated, err := skill.InspectDir(skillDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Upload(ctx, skUpdated, syncer.UploadOptions{}); err != nil {
		t.Fatalf("Upload updated skill failed: %v", err)
	}

	// Verify Bucket only keeps the single `ops-helper.tgz` + `index.yaml` (zero historical bloat)
	objs, err := store.List(ctx, "skills/")
	if err != nil || len(objs) != 2 {
		t.Fatalf("expected exactly 2 objects (index.yaml + ops-helper.tgz), got %d: %+v", len(objs), objs)
	}

	// 6. Check-only update detects hash drift without mutating local files
	checkStatuses, err := svc.Update(ctx, nil, true, fakeHome, true)
	if err != nil || len(checkStatuses) != 1 || !checkStatuses[0].NeedsUpdate || checkStatuses[0].Updated {
		t.Fatalf("unexpected check-only status: %+v err=%v", checkStatuses, err)
	}

	// 7. Apply update and verify content updated across symlinked agents
	applyStatuses, err := svc.Update(ctx, nil, true, fakeHome, false)
	if err != nil || len(applyStatuses) != 1 || !applyStatuses[0].Updated {
		t.Fatalf("unexpected apply status: %+v err=%v", applyStatuses, err)
	}
	piMD, err := os.ReadFile(filepath.Join(fakeHome, ".pi", "agent", "skills", "ops-helper", "SKILL.md"))
	if err != nil || !strings.Contains(string(piMD), "Updated instructions") {
		t.Fatalf("expected updated Pi SKILL.md, got: %q (err=%v)", string(piMD), err)
	}

	// 8. Delete `index.yaml` and verify `Reindex` reconstructs it accurately from `packages/*.tgz`
	if err := store.Delete(ctx, "skills/index.yaml"); err != nil {
		t.Fatal(err)
	}
	rebuilt, err := svc.Reindex(ctx)
	if err != nil {
		t.Fatalf("Reindex failed: %v", err)
	}
	rebuiltEntry, ok := rebuilt.Skills["ops-helper"]
	if !ok || rebuiltEntry.TreeHash != skUpdated.TreeHash || rebuiltEntry.URL != "packages/ops-helper.tgz" {
		t.Fatalf("unexpected rebuilt entry: %+v", rebuiltEntry)
	}

	// 9. Remove cleans up canonical dir, all 5 agent symlinks, and lockfile
	removed, err := syncer.Remove("ops-helper", true, fakeHome)
	if err != nil || len(removed) != 6 {
		t.Fatalf("Remove expected 6 cleaned paths, got %d (%v) err=%v", len(removed), removed, err)
	}
}
