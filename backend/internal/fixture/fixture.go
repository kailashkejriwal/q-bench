// Package fixture builds small datasets in the qdrant-benchmark archive format for tests.
package fixture

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type Test struct {
	Query      []float32      `json:"query"`
	Conditions map[string]any `json:"conditions"`
	ClosestIDs []int64        `json:"closest_ids"`
}

// Dataset is an in-memory dataset; tests compute their own exact neighbours.
type Dataset struct {
	Vectors  [][]float32
	Payloads []map[string]any // nil: no payloads.jsonl
	Tests    []Test
}

// Small builds a deterministic dataset of n vectors with dims dimensions and integer payload "a" = i%4.
// When filtered, each test query filters on a == q%4 and ground truth respects the filter.
func Small(n, dims, queries, k int, filtered bool) Dataset {
	d := Dataset{}
	for i := range n {
		v := make([]float32, dims)
		for j := range v {
			v[j] = float32(math.Sin(float64(i*dims+j) * 0.7))
		}
		d.Vectors = append(d.Vectors, v)
		if filtered {
			d.Payloads = append(d.Payloads, map[string]any{"a": i % 4})
		}
	}
	for q := range queries {
		query := slices.Clone(d.Vectors[(q*7)%n])
		query[0] += 0.01
		t := Test{Query: query, Conditions: map[string]any{}}
		var allowed func(int) bool = func(int) bool { return true }
		if filtered {
			want := q % 4
			t.Conditions = map[string]any{"and": []any{map[string]any{"a": map[string]any{"match": map[string]any{"value": want}}}}}
			allowed = func(i int) bool { return i%4 == want }
		}
		t.ClosestIDs = ExactNeighbors(d.Vectors, query, k, allowed)
		d.Tests = append(d.Tests, t)
	}
	return d
}

// ExactNeighbors returns the k most cosine-similar ids that pass allowed.
func ExactNeighbors(vectors [][]float32, q []float32, k int, allowed func(int) bool) []int64 {
	type scored struct {
		id    int64
		score float64
	}
	var all []scored
	for i, v := range vectors {
		if allowed(i) {
			all = append(all, scored{int64(i), Cosine(v, q)})
		}
	}
	slices.SortStableFunc(all, func(a, b scored) int {
		switch {
		case a.score > b.score:
			return -1
		case a.score < b.score:
			return 1
		}
		return 0
	})
	ids := make([]int64, 0, k)
	for _, s := range all[:min(k, len(all))] {
		ids = append(ids, s.id)
	}
	return ids
}

func Cosine(a, b []float32) float64 {
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	return dot / (math.Sqrt(na)*math.Sqrt(nb) + 1e-12)
}

// Write stores the dataset files in dir.
func (d Dataset) Write(t testing.TB, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vectors.npy"), Npy(d.Vectors), 0o644); err != nil {
		t.Fatal(err)
	}
	if d.Payloads != nil {
		writeJSONL(t, filepath.Join(dir, "payloads.jsonl"), d.Payloads)
	}
	writeJSONL(t, filepath.Join(dir, "tests.jsonl"), d.Tests)
}

func writeJSONL[T any](t testing.TB, path string, rows []T) {
	var buf bytes.Buffer
	for _, r := range rows {
		line, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(append(line, '\n'))
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Npy encodes a float32 matrix as a version-1 .npy file.
func Npy(rows [][]float32) []byte {
	cols := 0
	if len(rows) > 0 {
		cols = len(rows[0])
	}
	header := fmt.Sprintf("{'descr': '<f4', 'fortran_order': False, 'shape': (%d, %d), }", len(rows), cols)
	pad := 64 - (10+len(header)+1)%64
	header += strings.Repeat(" ", pad%64) + "\n"
	var buf bytes.Buffer
	buf.WriteString("\x93NUMPY\x01\x00")
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(header)))
	buf.WriteString(header)
	for _, r := range rows {
		for _, f := range r {
			_ = binary.Write(&buf, binary.LittleEndian, math.Float32bits(f))
		}
	}
	return buf.Bytes()
}

// TarGz archives the files in dir under prefix (e.g. "./"), like the published benchmark archives.
func TarGz(t testing.TB, dir, prefix string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if prefix != "" {
		_ = tw.WriteHeader(&tar.Header{Name: prefix, Typeflag: tar.TypeDir, Mode: 0o755})
	}
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := tw.WriteHeader(&tar.Header{Name: prefix + e.Name(), Mode: 0o644, Size: int64(len(raw)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write(raw)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// MD5 returns the "md5:<base64>" checksum used by the catalog.
func MD5(b []byte) string {
	sum := md5.Sum(b)
	return "md5:" + base64.StdEncoding.EncodeToString(sum[:])
}
