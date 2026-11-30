package storage_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gcxixi/skillctl/internal/storage"
	"github.com/gcxixi/skillctl/internal/storage/factory"
	"github.com/gcxixi/skillctl/internal/storage/oss"
)

func TestLocalFSProviderLifecycle(t *testing.T) {
	ctx := context.Background()
	p, err := factory.New(ctx, storage.Config{
		Provider: "localfs",
		Bucket:   t.TempDir(),
	})
	if err != nil {
		t.Fatalf("factory.New localfs: %v", err)
	}

	_, err = p.Head(ctx, "skills/missing.json")
	if !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("expected ErrNotFound on missing Head, got %v", err)
	}

	payload := []byte(`{"hello":"world"}`)
	if err := p.Put(ctx, "skills/index.json", bytes.NewReader(payload), int64(len(payload)), "application/json"); err != nil {
		t.Fatalf("Put: %v", err)
	}

	meta, err := p.Head(ctx, "skills/index.json")
	if err != nil || meta.Size != int64(len(payload)) {
		t.Fatalf("Head mismatch: meta=%+v err=%v", meta, err)
	}

	rc, _, err := p.Get(ctx, "skills/index.json")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(got, payload) {
		t.Fatalf("Get body mismatch: %q", string(got))
	}

	list, err := p.List(ctx, "skills/")
	if err != nil || len(list) != 1 {
		t.Fatalf("List mismatch: %+v err=%v", list, err)
	}

	if err := p.Delete(ctx, "skills/index.json"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := p.Head(ctx, "skills/index.json"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestR2AndOSSProvidersAgainstMockHTTPServer(t *testing.T) {
	if got := oss.NormalizeRegion("oss-cn-hangzhou"); got != "cn-hangzhou" {
		t.Fatalf("NormalizeRegion failed: %q", got)
	}

	var mu sync.Mutex
	objects := make(map[string][]byte)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		key := strings.TrimPrefix(r.URL.Path, "/")
		switch r.Method {
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			objects[key] = b
			w.Header().Set("ETag", `"mock-etag"`)
			w.WriteHeader(http.StatusOK)
		case http.MethodHead:
			b, ok := objects[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Length", "4")
			w.Header().Set("ETag", `"mock-etag"`)
			w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
			_ = b
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			b, ok := objects[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><Error><Code>NoSuchKey</Code><Message>Not found</Message></Error>`))
				return
			}
			w.Header().Set("ETag", `"mock-etag"`)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(b)
		case http.MethodDelete:
			delete(objects, key)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	for _, provName := range []string{"r2", "oss"} {
		p, err := factory.New(ctx, storage.Config{
			Provider:        provName,
			Bucket:          "test-bucket",
			Region:          "oss-cn-hangzhou",
			Endpoint:        srv.URL,
			UsePathStyle:    true,
			AccessKeyID:     "test-ak-123456",
			SecretAccessKey: "test-sk-654321",
		})
		if err != nil {
			t.Fatalf("[%s] factory.New failed: %v", provName, err)
		}
		if p.Name() != provName {
			t.Fatalf("expected provider name %q, got %q", provName, p.Name())
		}

		key := "skills/" + provName + "/blob.bin"
		if _, err := p.Head(ctx, key); !errors.Is(err, storage.ErrNotFound) {
			t.Fatalf("[%s] expected ErrNotFound on missing key, got %v", provName, err)
		}

		data := []byte("data")
		if err := p.Put(ctx, key, bytes.NewReader(data), int64(len(data)), "application/octet-stream"); err != nil {
			t.Fatalf("[%s] Put failed: %v", provName, err)
		}

		rc, _, err := p.Get(ctx, key)
		if err != nil {
			t.Fatalf("[%s] Get failed: %v", provName, err)
		}
		got, _ := io.ReadAll(rc)
		_ = rc.Close()
		if !bytes.Equal(got, data) {
			t.Fatalf("[%s] Get payload mismatch: %q", provName, string(got))
		}

		if err := p.Delete(ctx, key); err != nil {
			t.Fatalf("[%s] Delete failed: %v", provName, err)
		}
	}
}
