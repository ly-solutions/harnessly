package api

import (
	"context"
	"io/fs"
	"log/slog"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/config"
	"github.com/ly-solutions/harnessly/internal/safego"
	"github.com/ly-solutions/harnessly/internal/sites"
	"github.com/ly-solutions/harnessly/internal/webstatic"
)

const webAssetsPublishTimeout = 2 * time.Minute

// newWebAssetsFallback builds the shared S3 fallback store for hashed /assets/* and /agents/assets/* files so replicas
// running different builds during a rolling update can serve each other's bundles. Returns nil when no
// shared S3 bucket is configured (single-replica / self-hosted disk setups).
func newWebAssetsFallback(cfg *config.Config, log *slog.Logger) *webstatic.Fallback {
	if cfg == nil {
		return nil
	}
	if cfg.StorageS3() && cfg.S3.Endpoint != "" {
		b, err := sites.NewS3Blobs(sites.S3Config{
			Endpoint:  cfg.S3.Endpoint,
			Region:    cfg.S3.Region,
			Bucket:    cfg.S3.Bucket,
			Prefix:    cfg.S3.Prefix + "web-assets/",
			AccessKey: cfg.S3.AccessKey,
			SecretKey: cfg.S3.SecretKey,
		})
		if err != nil {
			log.Warn("web assets S3 fallback disabled", "error", err)
			return nil
		}
		return webstatic.NewFallback(b)
	}
	if st := cfg.Store; st.S3.Endpoint != "" {
		prefix := "web-assets/"
		if p := strings.Trim(st.S3.Prefix, "/"); p != "" {
			prefix = p + "/web-assets/"
		}
		b, err := sites.NewS3Blobs(sites.S3Config{
			Endpoint:  st.S3.Endpoint,
			Region:    st.S3.Region,
			Bucket:    st.S3.Bucket,
			Prefix:    prefix,
			AccessKey: st.S3.AccessKey,
			SecretKey: st.S3.SecretKey,
		})
		if err != nil {
			log.Warn("web assets S3 fallback disabled", "error", err)
			return nil
		}
		return webstatic.NewFallback(b)
	}
	return nil
}

// publishWebAssets uploads the embedded hub and workspace assets to the shared S3 store in the background.
func publishWebAssets(fb *webstatic.Fallback, hubFS, workspaceFS fs.FS, log *slog.Logger) {
	if fb == nil {
		return
	}
	safego.Go("publish web assets", func() {
		ctx, cancel := context.WithTimeout(context.Background(), webAssetsPublishTimeout)
		defer cancel()
		if hubFS != nil {
			if err := fb.Publish(ctx, "hub", hubFS); err != nil {
				log.Warn("web assets publish failed", "scope", "hub", "error", err)
			}
		}
		if workspaceFS != nil {
			if err := fb.Publish(ctx, "workspace", workspaceFS); err != nil {
				log.Warn("web assets publish failed", "scope", "workspace", "error", err)
			}
		}
	})
}
