package storage

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"
)

// ErrNotFound is returned when the requested object key does not exist in storage.
var ErrNotFound = errors.New("storage: object not found")

// ObjectMeta describes basic metadata of an object stored in a Provider.
type ObjectMeta struct {
	Key          string
	Size         int64
	ETag         string
	ContentType  string
	LastModified time.Time
}

// Provider defines the unified object storage interface implemented by R2, Aliyun OSS, and localfs.
type Provider interface {
	// Name returns the provider identifier (e.g., "r2", "oss", "localfs").
	Name() string

	// Put uploads an object stream to the specified key.
	Put(ctx context.Context, key string, body io.Reader, size int64, contentType string) error

	// Get downloads an object stream and its metadata. Returns ErrNotFound if missing.
	Get(ctx context.Context, key string) (io.ReadCloser, *ObjectMeta, error)

	// Head retrieves object metadata without downloading the body. Returns ErrNotFound if missing.
	Head(ctx context.Context, key string) (*ObjectMeta, error)

	// List enumerates all objects matching the given key prefix.
	List(ctx context.Context, prefix string) ([]ObjectMeta, error)

	// Delete removes an object key (idempotent if the object does not exist).
	Delete(ctx context.Context, key string) error
}

// Config contains resolved connection parameters for instantiating a storage Provider.
type Config struct {
	Provider        string // "r2" | "oss" | "localfs"
	Bucket          string // Bucket name (or root path for localfs)
	Prefix          string // Optional key namespace prefix (default: "skills")
	AccountID       string // Cloudflare Account ID (for R2)
	Region          string // OSS region (e.g., "cn-hangzhou" or "oss-cn-hangzhou")
	Endpoint        string // Optional custom endpoint override
	UseCName        bool   // Optional CNAME custom domain flag for OSS
	UseInternal     bool   // Optional internal endpoint flag for OSS
	UsePathStyle    bool   // Optional path-style addressing flag for R2/S3
	AccessKeyID     string // Resolved Access Key ID
	SecretAccessKey string // Resolved Secret Access Key
	SessionToken    string // Optional temporary STS token
}

// JoinKey joins a base prefix and relative key components using forward slashes.
func JoinKey(parts ...string) string {
	var cleaned []string
	for _, p := range parts {
		t := strings.Trim(p, "/")
		if t != "" {
			cleaned = append(cleaned, t)
		}
	}
	return strings.Join(cleaned, "/")
}
