// Package catalog serves the approved dataset catalog from a versioned manifest, cached in memory.
package catalog

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"qbench/internal/contract"
)

// Catalog is the source of approved datasets.
type Catalog interface {
	List() (datasets []contract.CatalogDataset, version string)
	Get(id string) (contract.CatalogDataset, bool)
}

// Vector-count bounds (inclusive) for datasets offered to users.
const (
	MinVectors int64 = 100
	MaxVectors int64 = 1_000_000
)

// VectorRange limits another catalog to datasets whose declared vectorCount lies in [Min, Max]. Datasets without a
// declared count are excluded because their size can't be confirmed. Everything that resolves datasets through the
// catalog (list, get, download, run validation) sees the same subset.
type VectorRange struct {
	Inner    Catalog
	Min, Max int64
}

func WithVectorRange(inner Catalog, min, max int64) VectorRange {
	return VectorRange{Inner: inner, Min: min, Max: max}
}

func (r VectorRange) in(d contract.CatalogDataset) bool {
	return d.VectorCount >= r.Min && d.VectorCount <= r.Max
}

func (r VectorRange) List() ([]contract.CatalogDataset, string) {
	all, version := r.Inner.List()
	out := make([]contract.CatalogDataset, 0, len(all))
	for _, d := range all {
		if r.in(d) {
			out = append(out, d)
		}
	}
	return out, version
}

func (r VectorRange) Get(id string) (contract.CatalogDataset, bool) {
	d, ok := r.Inner.Get(id)
	if !ok || !r.in(d) {
		return contract.CatalogDataset{}, false
	}
	return d, true
}

type manifest struct {
	CatalogVersion string                    `json:"catalogVersion"`
	Datasets       []contract.CatalogDataset `json:"datasets"`
}

// FileCatalog reads a JSON manifest and caches it. The file is re-stat'ed at most once per refresh
// interval and only re-parsed when its size or modification time changes.
type FileCatalog struct {
	path         string
	refresh      time.Duration
	allowedHosts []string
	now          func() time.Time

	mu        sync.RWMutex
	datasets  []contract.CatalogDataset
	byID      map[string]contract.CatalogDataset
	version   string
	modTime   time.Time
	size      int64
	lastCheck time.Time
	loads     int
}

func NewFileCatalog(path string, refresh time.Duration, allowedHosts []string) (*FileCatalog, error) {
	c := &FileCatalog{path: path, refresh: refresh, allowedHosts: allowedHosts, now: time.Now}
	if err := c.reload(); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *FileCatalog) List() ([]contract.CatalogDataset, string) {
	c.maybeRefresh()
	c.mu.RLock()
	defer c.mu.RUnlock()
	return slices.Clone(c.datasets), c.version
}

func (c *FileCatalog) Get(id string) (contract.CatalogDataset, bool) {
	c.maybeRefresh()
	c.mu.RLock()
	defer c.mu.RUnlock()
	d, ok := c.byID[id]
	return d, ok
}

func (c *FileCatalog) maybeRefresh() {
	c.mu.RLock()
	due := c.now().Sub(c.lastCheck) >= c.refresh
	c.mu.RUnlock()
	if !due {
		return
	}
	info, err := os.Stat(c.path)
	c.mu.Lock()
	c.lastCheck = c.now()
	changed := err == nil && (!info.ModTime().Equal(c.modTime) || info.Size() != c.size)
	c.mu.Unlock()
	if err != nil {
		slog.Warn("catalog stat failed; serving cached catalog", "path", c.path, "err", err)
		return
	}
	if changed {
		if err := c.reload(); err != nil {
			slog.Error("catalog reload failed; serving cached catalog", "path", c.path, "err", err)
		}
	}
}

func (c *FileCatalog) reload() error {
	info, err := os.Stat(c.path)
	if err != nil {
		return fmt.Errorf("catalog: %w", err)
	}
	raw, err := os.ReadFile(c.path)
	if err != nil {
		return fmt.Errorf("catalog: %w", err)
	}
	var m manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return fmt.Errorf("catalog %s: %w", c.path, err)
	}
	byID, err := validate(m, c.allowedHosts)
	if err != nil {
		return fmt.Errorf("catalog %s: %w", c.path, err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.datasets, c.byID, c.version = m.Datasets, byID, m.CatalogVersion
	c.modTime, c.size, c.lastCheck = info.ModTime(), info.Size(), c.now()
	c.loads++
	slog.Info("catalog loaded", "version", m.CatalogVersion, "datasets", len(m.Datasets))
	return nil
}

func validate(m manifest, allowedHosts []string) (map[string]contract.CatalogDataset, error) {
	if m.CatalogVersion == "" {
		return nil, fmt.Errorf("catalogVersion is required")
	}
	byID := make(map[string]contract.CatalogDataset, len(m.Datasets))
	for _, d := range m.Datasets {
		if d.ID == "" || d.Version == "" {
			return nil, fmt.Errorf("dataset %q: id and version are required", d.ID)
		}
		if strings.ContainsAny(d.ID+d.Version, `/\@ `) || strings.Contains(d.ID+d.Version, "..") {
			return nil, fmt.Errorf("dataset %q: id/version contain disallowed characters", d.ID)
		}
		if _, dup := byID[d.ID]; dup {
			return nil, fmt.Errorf("dataset %q: duplicate id", d.ID)
		}
		u, err := url.Parse(d.Source.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
			return nil, fmt.Errorf("dataset %q: source.url must be an http(s) URL", d.ID)
		}
		if !slices.Contains(allowedHosts, u.Hostname()) {
			return nil, fmt.Errorf("dataset %q: download host %q is not in QBENCH_ALLOWED_DOWNLOAD_HOSTS", d.ID, u.Hostname())
		}
		if algo, val, ok := strings.Cut(d.Source.Checksum, ":"); !ok || val == "" || (algo != "md5" && algo != "sha256") {
			return nil, fmt.Errorf("dataset %q: source.checksum must be md5:<base64> or sha256:<hex>", d.ID)
		}
		if d.Source.Format != "qdrant-benchmark-tgz" {
			return nil, fmt.Errorf("dataset %q: unsupported source.format %q", d.ID, d.Source.Format)
		}
		if len(d.Vectors) == 0 {
			return nil, fmt.Errorf("dataset %q: at least one vector definition is required", d.ID)
		}
		byID[d.ID] = d
	}
	return byID, nil
}
