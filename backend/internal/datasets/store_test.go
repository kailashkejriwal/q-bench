package datasets_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"qbench/internal/contract"
	"qbench/internal/datasets"
	"qbench/internal/fixture"
)

type archiveServer struct {
	*httptest.Server
	archive  []byte
	requests atomic.Int32
	ranged   atomic.Int32
}

func newArchiveServer(t *testing.T, archive []byte) *archiveServer {
	s := &archiveServer{archive: archive}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.requests.Add(1)
		if r.Header.Get("Range") != "" {
			s.ranged.Add(1)
		}
		http.ServeContent(w, r, "ds.tgz", time.Time{}, bytes.NewReader(s.archive))
	}))
	t.Cleanup(s.Close)
	return s
}

func buildArchive(t *testing.T, prefix string) ([]byte, datasets.Layout) {
	dir := t.TempDir()
	d := fixture.Small(50, 4, 5, 3, true)
	d.Write(t, dir)
	l, err := datasets.Inspect(dir)
	if err != nil {
		t.Fatal(err)
	}
	return fixture.TarGz(t, dir, prefix), l
}

func catalogEntry(url string, archive []byte, l datasets.Layout) contract.CatalogDataset {
	return contract.CatalogDataset{
		ID: "small", Version: "1", Name: "Small",
		VectorCount:         l.Rows,
		Vectors:             []contract.DatasetVector{{Name: "default", Kind: "dense", Dimensions: int(l.Dims), Distance: "Cosine"}},
		SupportedQueryTypes: []string{"dense"}, SupportsFiltering: true,
		PayloadFields: []contract.PayloadField{{Name: "a", Type: "integer", Filterable: true}},
		Source:        contract.DatasetSource{URL: url, SizeBytes: int64(len(archive)), Checksum: fixture.MD5(archive), Format: "qdrant-benchmark-tgz"},
		GroundTruth:   &contract.GroundTruth{Neighbors: l.Neighbors, Filtered: l.Filtered},
	}
}

func openStore(t *testing.T, root string) *datasets.FSStore {
	t.Helper()
	s, err := datasets.OpenFSStore(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDownloadVerifyPublishAndReuseAcrossRestart(t *testing.T) {
	for _, prefix := range []string{"./", ""} {
		archive, l := buildArchive(t, prefix)
		srv := newArchiveServer(t, archive)
		d := catalogEntry(srv.URL+"/ds.tgz", archive, l)
		root := t.TempDir()

		s := openStore(t, root)
		if st := s.Status(d); st.Status != contract.LocalNotDownloaded || st.TotalBytes != int64(len(archive)) {
			t.Fatalf("initial status = %+v", st)
		}
		s.StartDownload(d)
		s.StartDownload(d) // deduplicated while in flight
		s.Wait()
		st := s.Status(d)
		if st.Status != contract.LocalReady || st.VerifiedAt == nil {
			t.Fatalf("status = %+v", st)
		}
		if n := srv.requests.Load(); n != 1 {
			t.Fatalf("expected 1 download request, got %d", n)
		}
		path, err := s.ReadyPath(d)
		if err != nil || path != filepath.Join(root, "small", "1") {
			t.Fatalf("ReadyPath = %q, %v", path, err)
		}
		if leftovers, _ := os.ReadDir(filepath.Join(root, ".tmp")); len(leftovers) != 0 {
			t.Fatalf("temp files left behind: %v", leftovers)
		}

		// Restart: verified data is reused without another download.
		s2 := openStore(t, root)
		if st := s2.Status(d); st.Status != contract.LocalReady {
			t.Fatalf("after restart status = %+v", st)
		}
		s2.StartDownload(d)
		s2.Wait()
		if n := srv.requests.Load(); n != 1 {
			t.Fatalf("ready dataset was downloaded again (%d requests)", n)
		}
	}
}

func TestChecksumMismatchIsNotPublished(t *testing.T) {
	archive, l := buildArchive(t, "./")
	srv := newArchiveServer(t, archive)
	d := catalogEntry(srv.URL+"/ds.tgz", archive, l)
	d.Source.Checksum = fixture.MD5([]byte("something else"))
	root := t.TempDir()
	s := openStore(t, root)
	s.StartDownload(d)
	s.Wait()
	st := s.Status(d)
	if st.Status != contract.LocalFailed || !strings.Contains(st.Error, "checksum") {
		t.Fatalf("status = %+v", st)
	}
	if _, err := os.Stat(filepath.Join(root, "small", "1")); !os.IsNotExist(err) {
		t.Fatalf("unverified data was published: %v", err)
	}
	if _, err := s.ReadyPath(d); err == nil {
		t.Fatal("ReadyPath should fail for a failed dataset")
	}
}

func TestResumesPartialDownload(t *testing.T) {
	archive, l := buildArchive(t, "./")
	srv := newArchiveServer(t, archive)
	d := catalogEntry(srv.URL+"/ds.tgz", archive, l)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".tmp", "small@1.part"), archive[:len(archive)/2], 0o644); err != nil {
		t.Fatal(err)
	}
	s := openStore(t, root)
	s.StartDownload(d)
	s.Wait()
	if st := s.Status(d); st.Status != contract.LocalReady {
		t.Fatalf("status = %+v", st)
	}
	if srv.ranged.Load() != 1 {
		t.Fatal("expected a Range request to resume the partial file")
	}
}

func TestMissingFilesAfterRestartAreReported(t *testing.T) {
	archive, l := buildArchive(t, "./")
	srv := newArchiveServer(t, archive)
	d := catalogEntry(srv.URL+"/ds.tgz", archive, l)
	root := t.TempDir()
	s := openStore(t, root)
	s.StartDownload(d)
	s.Wait()
	if err := os.Remove(filepath.Join(root, "small", "1", datasets.VectorsFile)); err != nil {
		t.Fatal(err)
	}
	s2 := openStore(t, root)
	if st := s2.Status(d); st.Status != contract.LocalFailed || !strings.Contains(st.Error, "missing") {
		t.Fatalf("status = %+v", st)
	}
	// Re-download recovers.
	s2.StartDownload(d)
	s2.Wait()
	if st := s2.Status(d); st.Status != contract.LocalReady {
		t.Fatalf("after re-download status = %+v", st)
	}
}

func TestCatalogChecksumChangeInvalidatesReadyData(t *testing.T) {
	archive, l := buildArchive(t, "./")
	srv := newArchiveServer(t, archive)
	d := catalogEntry(srv.URL+"/ds.tgz", archive, l)
	s := openStore(t, t.TempDir())
	s.StartDownload(d)
	s.Wait()
	d.Source.Checksum = fixture.MD5([]byte("new upstream archive"))
	if st := s.Status(d); st.Status != contract.LocalFailed {
		t.Fatalf("status = %+v", st)
	}
}

func TestArchiveMustMatchCatalogMetadata(t *testing.T) {
	archive, l := buildArchive(t, "./")
	srv := newArchiveServer(t, archive)
	d := catalogEntry(srv.URL+"/ds.tgz", archive, l)
	d.Vectors[0].Dimensions = 8
	s := openStore(t, t.TempDir())
	s.StartDownload(d)
	s.Wait()
	if st := s.Status(d); st.Status != contract.LocalFailed || !strings.Contains(st.Error, "dimensions") {
		t.Fatalf("status = %+v", st)
	}
}
