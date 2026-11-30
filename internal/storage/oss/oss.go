package oss

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	alioss "github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"

	"github.com/gcxixi/skillctl/internal/storage"
)

// Provider implements storage.Provider backed by Alibaba Cloud OSS native SDK v2.
type Provider struct {
	client *alioss.Client
	bucket string
}

// New creates an Alibaba Cloud OSS storage provider.
func New(_ context.Context, cfg storage.Config) (*Provider, error) {
	if strings.TrimSpace(cfg.Bucket) == "" {
		return nil, fmt.Errorf("oss: bucket is required")
	}
	region := NormalizeRegion(cfg.Region)
	if region == "" {
		return nil, fmt.Errorf("oss: region is required (e.g. \"cn-hangzhou\" or \"oss-cn-hangzhou\")")
	}
	if strings.TrimSpace(cfg.AccessKeyID) == "" || strings.TrimSpace(cfg.SecretAccessKey) == "" {
		return nil, fmt.Errorf("oss: access_key_id and secret_access_key are required (set via `skillctl auth set` in macOS security keychain or env vars)")
	}

	var credProvider credentials.CredentialsProvider
	if cfg.SessionToken != "" {
		credProvider = credentials.NewStaticCredentialsProvider(cfg.AccessKeyID, cfg.SecretAccessKey, cfg.SessionToken)
	} else {
		credProvider = credentials.NewStaticCredentialsProvider(cfg.AccessKeyID, cfg.SecretAccessKey)
	}

	ossCfg := alioss.LoadDefaultConfig().
		WithRegion(region).
		WithCredentialsProvider(credProvider)

	if ep := strings.TrimSpace(cfg.Endpoint); ep != "" {
		ossCfg = ossCfg.WithEndpoint(ep)
	}
	if cfg.UseCName {
		ossCfg = ossCfg.WithUseCName(true)
	}
	if cfg.UseInternal {
		ossCfg = ossCfg.WithUseInternalEndpoint(true)
	}
	if cfg.UsePathStyle {
		ossCfg = ossCfg.WithUsePathStyle(true)
	}

	return &Provider{
		client: alioss.NewClient(ossCfg),
		bucket: cfg.Bucket,
	}, nil
}

// NormalizeRegion strips an optional "oss-" prefix so both "oss-cn-hangzhou" and "cn-hangzhou" work seamlessly.
func NormalizeRegion(region string) string {
	r := strings.TrimSpace(region)
	r = strings.TrimPrefix(r, "oss-")
	return r
}

func (p *Provider) Name() string {
	return "oss"
}

func (p *Provider) Put(ctx context.Context, key string, body io.Reader, size int64, contentType string) error {
	key = strings.TrimPrefix(key, "/")
	req := &alioss.PutObjectRequest{
		Bucket: alioss.Ptr(p.bucket),
		Key:    alioss.Ptr(key),
		Body:   body,
	}
	if size >= 0 {
		req.ContentLength = alioss.Ptr(size)
	}
	if contentType != "" {
		req.ContentType = alioss.Ptr(contentType)
	}
	if _, err := p.client.PutObject(ctx, req); err != nil {
		return fmt.Errorf("oss put %q: %w", key, err)
	}
	return nil
}

func (p *Provider) Get(ctx context.Context, key string) (io.ReadCloser, *storage.ObjectMeta, error) {
	key = strings.TrimPrefix(key, "/")
	out, err := p.client.GetObject(ctx, &alioss.GetObjectRequest{
		Bucket: alioss.Ptr(p.bucket),
		Key:    alioss.Ptr(key),
	})
	if err != nil {
		if isNotFound(err) {
			return nil, nil, storage.ErrNotFound
		}
		return nil, nil, fmt.Errorf("oss get %q: %w", key, err)
	}

	meta := &storage.ObjectMeta{
		Key:         key,
		Size:        out.ContentLength,
		ETag:        strings.Trim(alioss.ToString(out.ETag), `"`),
		ContentType: alioss.ToString(out.ContentType),
	}
	if out.LastModified != nil {
		meta.LastModified = *out.LastModified
	}
	return out.Body, meta, nil
}

func (p *Provider) Head(ctx context.Context, key string) (*storage.ObjectMeta, error) {
	key = strings.TrimPrefix(key, "/")
	out, err := p.client.HeadObject(ctx, &alioss.HeadObjectRequest{
		Bucket: alioss.Ptr(p.bucket),
		Key:    alioss.Ptr(key),
	})
	if err != nil {
		if isNotFound(err) {
			return nil, storage.ErrNotFound
		}
		return nil, fmt.Errorf("oss head %q: %w", key, err)
	}

	meta := &storage.ObjectMeta{
		Key:         key,
		Size:        out.ContentLength,
		ETag:        strings.Trim(alioss.ToString(out.ETag), `"`),
		ContentType: alioss.ToString(out.ContentType),
	}
	if out.LastModified != nil {
		meta.LastModified = *out.LastModified
	}
	return meta, nil
}

func (p *Provider) List(ctx context.Context, prefix string) ([]storage.ObjectMeta, error) {
	prefix = strings.TrimPrefix(prefix, "/")
	var items []storage.ObjectMeta
	var token *string

	for {
		out, err := p.client.ListObjectsV2(ctx, &alioss.ListObjectsV2Request{
			Bucket:            alioss.Ptr(p.bucket),
			Prefix:            alioss.Ptr(prefix),
			ContinuationToken: token,
		})
		if err != nil {
			return nil, fmt.Errorf("oss list %q: %w", prefix, err)
		}
		for _, obj := range out.Contents {
			var modTime time.Time
			if obj.LastModified != nil {
				modTime = *obj.LastModified
			}
			items = append(items, storage.ObjectMeta{
				Key:          alioss.ToString(obj.Key),
				Size:         obj.Size,
				ETag:         strings.Trim(alioss.ToString(obj.ETag), `"`),
				LastModified: modTime,
			})
		}
		if !out.IsTruncated || out.NextContinuationToken == nil {
			break
		}
		token = out.NextContinuationToken
	}
	return items, nil
}

func (p *Provider) Delete(ctx context.Context, key string) error {
	key = strings.TrimPrefix(key, "/")
	_, err := p.client.DeleteObject(ctx, &alioss.DeleteObjectRequest{
		Bucket: alioss.Ptr(p.bucket),
		Key:    alioss.Ptr(key),
	})
	if err != nil && !isNotFound(err) {
		return fmt.Errorf("oss delete %q: %w", key, err)
	}
	return nil
}

func isNotFound(err error) bool {
	var svcErr *alioss.ServiceError
	if errors.As(err, &svcErr) {
		if svcErr.StatusCode == http.StatusNotFound || svcErr.Code == "NoSuchKey" {
			return true
		}
	}
	return false
}
