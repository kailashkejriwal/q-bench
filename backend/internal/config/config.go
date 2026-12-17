// Package config loads backend settings from environment variables.
package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Addr                 string
	DataDir              string
	CatalogPath          string
	SchemaPath           string
	CatalogRefresh       time.Duration
	AllowedDownloadHosts []string
	CORSOrigins          []string
	PublicOrigin         string
	AllowLoopbackOrigins bool

	DockerBin    string
	QdrantImage  string
	QdrantCPUs   string
	QdrantMemory string

	MaxConcurrentRuns int
	SearchParallel    int
	MaxQueries        int
	WarmupQueries     int
	UploadBatchSize   int
	UploadParallel    int
	SampleInterval    time.Duration
	IndexingTimeout   time.Duration
	KeepContainer     bool

	// Chat assistant via the NAI gateway; always enabled (QBENCH_LLM_ENABLED is deprecated and ignored).
	LLMEnabled    bool
	LLMAPIBase    string
	LLMModel      string // preselected only if the user's model list contains it
	LLMMaxTokens  int
	LLMTimeout    time.Duration
	LLMToolRounds int
	// LLMCompatibleModels is the reviewed list of model IDs verified for tool calling.
	// The gateway's /models response does not say which models support tools, so only
	// these are offered. Defaults to LLMModel alone.
	LLMCompatibleModels []string

	// Session lifetimes for NuToken persistence (server-side, memory-only).
	SessionIdleTimeout      time.Duration
	SessionAbsoluteLifetime time.Duration
	SessionCookieName       string
	SessionCookieSecure     bool
}

func Load() (Config, error) {
	c := Config{
		Addr:                 env("QBENCH_ADDR", ":8080"),
		DataDir:              env("QBENCH_DATA_DIR", "./data"),
		CatalogPath:          env("QBENCH_CATALOG", "config/catalog.json"),
		SchemaPath:           env("QBENCH_SCHEMA", "config/schema.json"),
		AllowedDownloadHosts: list(env("QBENCH_ALLOWED_DOWNLOAD_HOSTS", "storage.googleapis.com")),
		CORSOrigins:          list(env("QBENCH_CORS_ORIGINS", "http://localhost:3000")),
		PublicOrigin:         env("QBENCH_PUBLIC_ORIGIN", ""),
		DockerBin:            env("QBENCH_DOCKER_BIN", "docker"),
		QdrantImage:          env("QBENCH_QDRANT_IMAGE", "qdrant/qdrant:v1.13.4"),
		QdrantCPUs:           env("QBENCH_QDRANT_CPUS", ""),
		QdrantMemory:         env("QBENCH_QDRANT_MEMORY", ""),
	}
	var err error
	parse := func(name string, fn func() error) {
		if err == nil {
			if e := fn(); e != nil {
				err = fmt.Errorf("%s: %w", name, e)
			}
		}
	}
	parse("QBENCH_CATALOG_REFRESH", func() (e error) { c.CatalogRefresh, e = duration("QBENCH_CATALOG_REFRESH", "30s"); return })
	parse("QBENCH_SAMPLE_INTERVAL", func() (e error) { c.SampleInterval, e = duration("QBENCH_SAMPLE_INTERVAL", "2s"); return })
	parse("QBENCH_INDEXING_TIMEOUT", func() (e error) { c.IndexingTimeout, e = duration("QBENCH_INDEXING_TIMEOUT", "2h"); return })
	parse("QBENCH_MAX_CONCURRENT_RUNS", func() (e error) { c.MaxConcurrentRuns, e = positive("QBENCH_MAX_CONCURRENT_RUNS", 1); return })
	parse("QBENCH_SEARCH_PARALLEL", func() (e error) { c.SearchParallel, e = positive("QBENCH_SEARCH_PARALLEL", 8); return })
	parse("QBENCH_UPLOAD_BATCH_SIZE", func() (e error) { c.UploadBatchSize, e = positive("QBENCH_UPLOAD_BATCH_SIZE", 256); return })
	parse("QBENCH_UPLOAD_PARALLEL", func() (e error) { c.UploadParallel, e = positive("QBENCH_UPLOAD_PARALLEL", 4); return })
	parse("QBENCH_MAX_QUERIES", func() (e error) { c.MaxQueries, e = nonNegative("QBENCH_MAX_QUERIES", 0); return })
	parse("QBENCH_WARMUP_QUERIES", func() (e error) { c.WarmupQueries, e = nonNegative("QBENCH_WARMUP_QUERIES", 100); return })
	parse("QBENCH_KEEP_CONTAINER", func() (e error) {
		c.KeepContainer, e = strconv.ParseBool(env("QBENCH_KEEP_CONTAINER", "false"))
		return
	})

	// QBENCH_LLM_ENABLED is deprecated: live chat is always enabled. Keep parsing for backward compat but force true.
	parse("QBENCH_LLM_ENABLED", func() (e error) { c.LLMEnabled, e = strconv.ParseBool(env("QBENCH_LLM_ENABLED", "true")); return })
	c.LLMEnabled = true
	c.LLMAPIBase = env("QBENCH_LLM_API_BASE", "https://tokens.corp.nutanix.com/enterpriseai/gateway/v1")
	c.LLMModel = env("QBENCH_LLM_MODEL", "muse-spark-816b")
	parse("QBENCH_LLM_MAX_TOKENS", func() (e error) { c.LLMMaxTokens, e = positive("QBENCH_LLM_MAX_TOKENS", 4096); return })
	parse("QBENCH_LLM_TIMEOUT", func() (e error) { c.LLMTimeout, e = duration("QBENCH_LLM_TIMEOUT", "90s"); return })
	parse("QBENCH_LLM_MAX_TOOL_ROUNDS", func() (e error) { c.LLMToolRounds, e = positive("QBENCH_LLM_MAX_TOOL_ROUNDS", 6); return })
	c.LLMCompatibleModels = list(env("QBENCH_LLM_COMPATIBLE_MODELS", c.LLMModel))
	parse("QBENCH_SESSION_IDLE_TIMEOUT", func() (e error) { c.SessionIdleTimeout, e = duration("QBENCH_SESSION_IDLE_TIMEOUT", "30m"); return })
	parse("QBENCH_SESSION_ABSOLUTE_LIFETIME", func() (e error) { c.SessionAbsoluteLifetime, e = duration("QBENCH_SESSION_ABSOLUTE_LIFETIME", "8h"); return })
	c.SessionCookieName = env("QBENCH_SESSION_COOKIE_NAME", "qbench_session")
	parse("QBENCH_SESSION_COOKIE_SECURE", func() (e error) {
		c.SessionCookieSecure, e = strconv.ParseBool(env("QBENCH_SESSION_COOKIE_SECURE", "true"))
		return
	})
	parse("QBENCH_ALLOW_LOOPBACK_ORIGINS", func() (e error) {
		c.AllowLoopbackOrigins, e = strconv.ParseBool(env("QBENCH_ALLOW_LOOPBACK_ORIGINS", "true"))
		return
	})
	// Merge QBENCH_PUBLIC_ORIGIN into CORS allowlist so same-origin VM proxy works without extra CORS config.
	if c.PublicOrigin != "" {
		found := false
		for _, o := range c.CORSOrigins {
			if o == c.PublicOrigin {
				found = true
				break
			}
		}
		if !found {
			c.CORSOrigins = append(c.CORSOrigins, c.PublicOrigin)
		}
		if u, err := url.Parse(c.PublicOrigin); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			err = fmt.Errorf("QBENCH_PUBLIC_ORIGIN is invalid: %q (must be https://host:3000)", c.PublicOrigin)
			return c, err
		}
	}
	if err != nil {
		return c, err
	}
	// Always validate gateway URL since chat is always enabled.
	if strings.TrimSpace(c.LLMAPIBase) == "" {
		return c, fmt.Errorf("QBENCH_LLM_API_BASE is required (live chat is always enabled)")
	}
	u, err := url.Parse(c.LLMAPIBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return c, fmt.Errorf("QBENCH_LLM_API_BASE is invalid: %q (must be https://...)", c.LLMAPIBase)
	}
	if c.DataDir, err = filepath.Abs(c.DataDir); err != nil {
		return c, err
	}
	return c, nil
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func list(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func duration(key, def string) (time.Duration, error) {
	d, err := time.ParseDuration(env(key, def))
	if err == nil && d <= 0 {
		err = fmt.Errorf("must be positive")
	}
	return d, err
}

func positive(key string, def int) (int, error) {
	n, err := strconv.Atoi(env(key, strconv.Itoa(def)))
	if err == nil && n < 1 {
		err = fmt.Errorf("must be >= 1")
	}
	return n, err
}

func nonNegative(key string, def int) (int, error) {
	n, err := strconv.Atoi(env(key, strconv.Itoa(def)))
	if err == nil && n < 0 {
		err = fmt.Errorf("must be >= 0")
	}
	return n, err
}

func positiveInt(key string, def int) int {
	n, _ := strconv.Atoi(env(key, strconv.Itoa(def)))
	if n < 1 {
		return def
	}
	return n
}
