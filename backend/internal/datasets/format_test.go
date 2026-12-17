package datasets_test

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qbench/internal/datasets"
	"qbench/internal/fixture"
)

func TestNpyRoundTrip(t *testing.T) {
	rows := [][]float32{{1, 2, 3}, {4, 5, 6}}
	path := filepath.Join(t.TempDir(), "v.npy")
	if err := os.WriteFile(path, fixture.Npy(rows), 0o644); err != nil {
		t.Fatal(err)
	}
	vr, err := datasets.OpenVectors(path)
	if err != nil {
		t.Fatal(err)
	}
	defer vr.Close()
	if vr.H.Rows != 2 || vr.H.Cols != 3 {
		t.Fatalf("shape = %dx%d", vr.H.Rows, vr.H.Cols)
	}
	dst := make([]float32, 3)
	for i := range rows {
		if err := vr.Next(dst); err != nil {
			t.Fatal(err)
		}
		for j := range dst {
			if dst[j] != rows[i][j] {
				t.Fatalf("row %d = %v", i, dst)
			}
		}
	}
	if err := vr.Next(dst); err != io.EOF {
		t.Fatalf("want EOF, got %v", err)
	}
}

func TestNpyRejectsUnsupported(t *testing.T) {
	good := fixture.Npy([][]float32{{1}})
	for name, raw := range map[string][]byte{
		"float64": bytes.Replace(good, []byte("<f4"), []byte("<f8"), 1),
		"fortran": bytes.Replace(good, []byte("False"), []byte("True "), 1),
		"magic":   append([]byte("NOTNPY"), good[6:]...),
	} {
		if _, err := datasets.ReadNpyHeader(bytes.NewReader(raw)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestInspectScansAllTests(t *testing.T) {
	d := fixture.Small(40, 4, 6, 5, true)
	d.Tests[0].ClosestIDs = d.Tests[0].ClosestIDs[:2] // selective filter: fewer exact neighbours
	dir := t.TempDir()
	d.Write(t, dir)
	l, err := datasets.Inspect(dir)
	if err != nil {
		t.Fatal(err)
	}
	if l.Rows != 40 || l.Dims != 4 || !l.HasPayloads || l.Tests != 6 || l.Neighbors != 5 || !l.Filtered {
		t.Fatalf("layout = %+v", l)
	}

	d.Tests[3].ClosestIDs[0] = 999
	d.Write(t, dir)
	if _, err := datasets.Inspect(dir); err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Fatalf("want out-of-range error, got %v", err)
	}
}

func TestInspectDetectsTruncatedVectors(t *testing.T) {
	dir := t.TempDir()
	fixture.Small(10, 4, 2, 3, false).Write(t, dir)
	path := filepath.Join(dir, datasets.VectorsFile)
	info, _ := os.Stat(path)
	if err := os.Truncate(path, info.Size()-4); err != nil {
		t.Fatal(err)
	}
	if _, err := datasets.Inspect(dir); err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("want truncated error, got %v", err)
	}
}
