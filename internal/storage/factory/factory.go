package factory

import (
	"context"
	"fmt"
	"strings"

	"github.com/gcxixi/skillctl/internal/storage"
	"github.com/gcxixi/skillctl/internal/storage/localfs"
	"github.com/gcxixi/skillctl/internal/storage/oss"
	"github.com/gcxixi/skillctl/internal/storage/r2"
)

// New instantiates a concrete storage.Provider according to cfg.Provider.
func New(ctx context.Context, cfg storage.Config) (storage.Provider, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.Provider)) {
	case "r2", "cloudflare-r2":
		return r2.New(ctx, cfg)
	case "oss", "aliyun-oss", "alibaba-oss":
		return oss.New(ctx, cfg)
	case "localfs", "fs", "local":
		return localfs.New(cfg.Bucket)
	default:
		return nil, fmt.Errorf("unsupported storage provider %q (expected \"r2\", \"oss\", or \"localfs\")", cfg.Provider)
	}
}
