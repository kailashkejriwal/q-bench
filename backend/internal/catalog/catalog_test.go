package catalog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"qbench/internal/contract"
)

const entry = `{"id":%q,"version":"1","name":"n","vectors":[{"name":"default","kind":"dense","dimensions":4,"distance":"Cosine"}],
 "supportedQueryTypes":["dense"],"payloadFields":[],"supportedQuantization":[],
 "source":{"url":"https://storage.googleapis.com/x.tgz","sizeBytes":1,"checksum":"md5:AAAA","format":"qdrant-benchmark-tgz"}}`

func manifestJSON(version string, ids ...string) string {
	var parts []string
	for _, id := range ids {
		parts = append(parts, strings.Replace(entry, "%q", `"`+id+`"`, 1))
	}
	return `{"catalogVersion":"` + version + `","datasets":[` + strings.Join(parts, ",") + `]}`
}

func TestCachedWithBoundedRefresh(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.json")
	if err := os.WriteFile(path, []byte(manifestJSON("v1", "a")), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := NewFileCatalog(path, time.Minute, []string{"storage.googleapis.com"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	c.now = func() time.Time { return now }

	for range 100 {
		c.List()
		c.Get("a")
	}
	if c.loads != 1 {
		t.Fatalf("catalog re-read on every request: %d loads", c.loads)
	}

	if err := os.WriteFile(path, []byte(manifestJSON("v2", "a", "b")), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, v := c.List(); v != "v1" {
		t.Fatalf("refreshed before the interval elapsed: %s", v)
	}
	now = now.Add(2 * time.Minute)
	if ds, v := c.List(); v != "v2" || len(ds) != 2 {
		t.Fatalf("after refresh: %s %d", v, len(ds))
	}

	// A broken edit keeps serving the last good catalog.
	if err := os.WriteFile(path, []byte(`{"catalogVersion":"v3","datasets":[{"id":"x"`), 0o644); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	if _, v := c.List(); v != "v2" {
		t.Fatalf("broken catalog replaced the cached one: %s", v)
	}
}

func TestValidation(t *testing.T) {
	cases := map[string]string{
		"disallowed host": strings.Replace(manifestJSON("v", "a"), "storage.googleapis.com", "evil.example.com", 1),
		"bad checksum":    strings.Replace(manifestJSON("v", "a"), "md5:AAAA", "crc:1", 1),
		"duplicate id":    manifestJSON("v", "a", "a"),
		"path traversal":  manifestJSON("v", "../a"),
		"no version":      strings.Replace(manifestJSON("v", "a"), `"catalogVersion":"v"`, `"catalogVersion":""`, 1),
		"bad format":      strings.Replace(manifestJSON("v", "a"), "qdrant-benchmark-tgz", "zip", 1),
	}
	for name, body := range cases {
		path := filepath.Join(t.TempDir(), "catalog.json")
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := NewFileCatalog(path, time.Minute, []string{"storage.googleapis.com"}); err == nil {
			t.Errorf("%s: expected validation error", name)
		}
	}
}

type staticCatalog []contract.CatalogDataset

func (s staticCatalog) List() ([]contract.CatalogDataset, string) { return s, "test" }
func (s staticCatalog) Get(id string) (contract.CatalogDataset, bool) {
	for _, d := range s {
		if d.ID == id {
			return d, true
		}
	}
	return contract.CatalogDataset{}, false
}

func TestVectorRangeBoundaries(t *testing.T) {
	inner := staticCatalog{
		{ID: "unknown", VectorCount: 0},
		{ID: "below", VectorCount: 99},
		{ID: "min", VectorCount: 100},
		{ID: "max", VectorCount: 1_000_000},
		{ID: "above", VectorCount: 1_000_001},
	}
	c := WithVectorRange(inner, MinVectors, MaxVectors)
	ds, version := c.List()
	var ids []string
	for _, d := range ds {
		ids = append(ids, d.ID)
	}
	if version != "test" || strings.Join(ids, ",") != "min,max" {
		t.Fatalf("List = %v (version %s), want min,max", ids, version)
	}
	for id, want := range map[string]bool{"unknown": false, "below": false, "min": true, "max": true, "above": false, "missing": false} {
		if _, ok := c.Get(id); ok != want {
			t.Errorf("Get(%s) ok = %v, want %v", id, ok, want)
		}
	}
}

func TestShippedCatalogWithinVectorRange(t *testing.T) {
	fc, err := NewFileCatalog("../../config/catalog.json", time.Minute, []string{"storage.googleapis.com"})
	if err != nil {
		t.Fatal(err)
	}
	all, _ := fc.List()
	inRange, _ := WithVectorRange(fc, MinVectors, MaxVectors).List()
	if len(inRange) == 0 {
		t.Fatal("no shipped dataset is within the offered vector range")
	}
	for _, d := range all {
		in := d.VectorCount >= MinVectors && d.VectorCount <= MaxVectors
		found := false
		for _, r := range inRange {
			found = found || r.ID == d.ID
		}
		if in != found {
			t.Errorf("%s (%d vectors): offered=%v, want %v", d.ID, d.VectorCount, found, in)
		}
	}
}

func TestShippedCatalogIsValid(t *testing.T) {
	c, err := NewFileCatalog("../../config/catalog.json", time.Minute, []string{"storage.googleapis.com"})
	if err != nil {
		t.Fatal(err)
	}
	ds, _ := c.List()
	if len(ds) == 0 {
		t.Fatal("shipped catalog is empty")
	}
	for _, d := range ds {
		if d.GroundTruth == nil || d.VectorCount == 0 || d.Source.SizeBytes == 0 {
			t.Errorf("%s: missing verified metadata", d.ID)
		}
		if d.SupportsFiltering != d.GroundTruth.Filtered {
			t.Errorf("%s: supportsFiltering=%v but ground truth filtered=%v", d.ID, d.SupportsFiltering, d.GroundTruth.Filtered)
		}
	}
}
