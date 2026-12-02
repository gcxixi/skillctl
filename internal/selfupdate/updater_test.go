package selfupdate_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gcxixi/skillctl/internal/selfupdate"
)

func buildMockTarGz(t *testing.T, binName string, content []byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	if err := tw.WriteHeader(&tar.Header{
		Name:     binName,
		Mode:     0o755,
		Size:     int64(len(content)),
		Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func TestSelfUpdateReplacesTargetExecutablePathAndVerifiesChecksum(t *testing.T) {
	newBinaryPayload := []byte("#!/bin/sh\necho skillctl-v0.9.0\n")
	assetName := "skillctl_v0.9.0_darwin_arm64.tar.gz"
	archiveBytes, archiveSHA := buildMockTarGz(t, "skillctl", newBinaryPayload)

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/gcxixi/skillctl/releases/latest":
			rel := selfupdate.ReleaseInfo{
				TagName: "v0.9.0",
				HTMLURL: srvURL + "/releases/v0.9.0",
				Assets: []selfupdate.ReleaseAsset{
					{
						Name:               assetName,
						Size:               int64(len(archiveBytes)),
						BrowserDownloadURL: srvURL + "/download/" + assetName,
					},
					{
						Name:               "checksums.txt",
						BrowserDownloadURL: srvURL + "/download/checksums.txt",
					},
				},
			}
			_ = json.NewEncoder(w).Encode(rel)
		case "/download/" + assetName:
			_, _ = w.Write(archiveBytes)
		case "/download/checksums.txt":
			fmt.Fprintf(w, "%s  %s\n", archiveSHA, assetName)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	// Prepare fake installed binary at a specific custom path
	binDir := t.TempDir()
	targetBin := filepath.Join(binDir, "skillctl")
	oldPayload := []byte("#!/bin/sh\necho skillctl-v0.3.0\n")
	if err := os.WriteFile(targetBin, oldPayload, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Same version skips download unless --force
	sameRes, err := selfupdate.Run(context.Background(), selfupdate.Options{
		CurrentVersion: "v0.9.0 (darwin/arm64)",
		APIBaseURL:     srv.URL,
		GOOS:           "darwin",
		GOARCH:         "arm64",
		ExecutablePath: targetBin,
	})
	if err != nil || !sameRes.UpToDate || sameRes.Updated {
		t.Fatalf("expected UpToDate skip, got res=%+v err=%v", sameRes, err)
	}

	// 2. Older version upgrades in-place at exact targetBin path
	upRes, err := selfupdate.Run(context.Background(), selfupdate.Options{
		CurrentVersion: "v0.3.0 (darwin/arm64)",
		APIBaseURL:     srv.URL,
		GOOS:           "darwin",
		GOARCH:         "arm64",
		ExecutablePath: targetBin,
	})
	if err != nil || !upRes.Updated || upRes.ExecutablePath != targetBin {
		t.Fatalf("expected successful in-place upgrade, got res=%+v err=%v", upRes, err)
	}

	gotBytes, err := os.ReadFile(targetBin)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotBytes, newBinaryPayload) {
		t.Fatalf("upgraded binary content mismatch: got %q", string(gotBytes))
	}
	info, err := os.Stat(targetBin)
	if err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("expected executable permission preserved at %s, mode=%v", targetBin, info.Mode())
	}
}

func TestSelfUpdateRejectsTamperedChecksumWithoutCorruptingExistingBinary(t *testing.T) {
	assetName := "skillctl_v0.9.0_linux_amd64.tar.gz"
	archiveBytes, _ := buildMockTarGz(t, "skillctl", []byte("tampered"))

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/gcxixi/skillctl/releases/latest":
			_ = json.NewEncoder(w).Encode(selfupdate.ReleaseInfo{
				TagName: "v0.9.0",
				Assets: []selfupdate.ReleaseAsset{
					{Name: assetName, BrowserDownloadURL: srvURL + "/download/" + assetName},
					{Name: "checksums.txt", BrowserDownloadURL: srvURL + "/download/checksums.txt"},
				},
			})
		case "/download/" + assetName:
			_, _ = w.Write(archiveBytes)
		case "/download/checksums.txt":
			fmt.Fprintf(w, "0000000000000000000000000000000000000000000000000000000000000000  %s\n", assetName)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	targetBin := filepath.Join(t.TempDir(), "skillctl")
	original := []byte("original-safe-binary")
	if err := os.WriteFile(targetBin, original, 0o755); err != nil {
		t.Fatal(err)
	}

	_, err := selfupdate.Run(context.Background(), selfupdate.Options{
		CurrentVersion: "v0.1.0",
		APIBaseURL:     srv.URL,
		GOOS:           "linux",
		GOARCH:         "amd64",
		ExecutablePath: targetBin,
	})
	if err == nil {
		t.Fatal("expected checksum mismatch error, got nil")
	}

	after, _ := os.ReadFile(targetBin)
	if !bytes.Equal(after, original) {
		t.Fatal("existing binary was corrupted despite checksum failure")
	}
}
