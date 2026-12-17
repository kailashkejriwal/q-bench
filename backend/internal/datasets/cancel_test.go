package datasets_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"qbench/internal/contract"
	"qbench/internal/datasets"
)

// stallingServer sends the first half of the archive, then holds the connection open until released (after which
// it serves normally, including Range requests) or until the client goes away.
type stallingServer struct {
	*httptest.Server
	archive       []byte
	released      chan struct{}
	releaseOnce   sync.Once
	sendLength    bool
	requests      atomic.Int32
	ranged        atomic.Int32
	clientAborted chan struct{}
}

func newStallingServer(t *testing.T, archive []byte, sendLength bool) *stallingServer {
	s := &stallingServer{archive: archive, released: make(chan struct{}), sendLength: sendLength, clientAborted: make(chan struct{}, 10)}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.requests.Add(1)
		if r.Header.Get("Range") != "" {
			s.ranged.Add(1)
		}
		select {
		case <-s.released:
			http.ServeContent(w, r, "ds.tgz", time.Time{}, bytes.NewReader(s.archive))
			return
		default:
		}
		if s.sendLength {
			w.Header().Set("Content-Length", strconv.Itoa(len(s.archive)))
		}
		w.WriteHeader(http.StatusOK)
		half := len(s.archive) / 2
		w.Write(s.archive[:half])
		w.(http.Flusher).Flush()
		select {
		case <-s.released:
			w.Write(s.archive[half:])
		case <-r.Context().Done():
			s.clientAborted <- struct{}{}
		}
	}))
	t.Cleanup(func() {
		s.release()
		s.Close()
	})
	return s
}

func (s *stallingServer) release() { s.releaseOnce.Do(func() { close(s.released) }) }

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitDone(t *testing.T, s *datasets.FSStore) {
	t.Helper()
	done := make(chan struct{})
	go func() { s.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("download goroutine did not stop")
	}
}

func TestProgressReportsRealBytesAndCatalogTotal(t *testing.T) {
	archive, l := buildArchive(t, "./")
	srv := newStallingServer(t, archive, true)
	d := catalogEntry(srv.URL+"/ds.tgz", archive, l)
	s := openStore(t, t.TempDir())

	s.StartDownload(d)
	waitFor(t, "first bytes", func() bool { return s.Status(d).BytesDownloaded > 0 })
	st := s.Status(d)
	if st.Status != contract.LocalDownloading || st.Phase != "downloading" ||
		st.BytesDownloaded != int64(len(archive)/2) || st.TotalBytes != int64(len(archive)) {
		t.Fatalf("mid-transfer status = %+v (archive %d bytes)", st, len(archive))
	}
	srv.release()
	waitDone(t, s)
	if st := s.Status(d); st.Status != contract.LocalReady || st.BytesDownloaded != int64(len(archive)) {
		t.Fatalf("final status = %+v", st)
	}
}

func TestUnknownTotalIsNotInvented(t *testing.T) {
	archive, l := buildArchive(t, "./")

	t.Run("no catalog size, no Content-Length", func(t *testing.T) {
		srv := newStallingServer(t, archive, false)
		d := catalogEntry(srv.URL+"/ds.tgz", archive, l)
		d.Source.SizeBytes = 0
		s := openStore(t, t.TempDir())
		if st := s.Status(d); st.TotalBytes != 0 {
			t.Fatalf("initial total = %d, want unknown (0)", st.TotalBytes)
		}
		s.StartDownload(d)
		waitFor(t, "first bytes", func() bool { return s.Status(d).BytesDownloaded > 0 })
		if st := s.Status(d); st.TotalBytes != 0 {
			t.Fatalf("total invented while downloading: %+v", st)
		}
		srv.release()
		waitDone(t, s)
		if st := s.Status(d); st.Status != contract.LocalReady {
			t.Fatalf("status = %+v", st)
		}
	})

	t.Run("no catalog size, server sends Content-Length", func(t *testing.T) {
		srv := newStallingServer(t, archive, true)
		d := catalogEntry(srv.URL+"/ds.tgz", archive, l)
		d.Source.SizeBytes = 0
		s := openStore(t, t.TempDir())
		s.StartDownload(d)
		waitFor(t, "first bytes", func() bool { return s.Status(d).BytesDownloaded > 0 })
		if st := s.Status(d); st.TotalBytes != int64(len(archive)) {
			t.Fatalf("total = %d, want Content-Length %d", st.TotalBytes, len(archive))
		}
		srv.release()
		waitDone(t, s)
	})
}

func TestConcurrentStartsDownloadOnce(t *testing.T) {
	archive, l := buildArchive(t, "./")
	srv := newStallingServer(t, archive, true)
	d := catalogEntry(srv.URL+"/ds.tgz", archive, l)
	s := openStore(t, t.TempDir())

	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() { defer wg.Done(); s.StartDownload(d) }()
	}
	wg.Wait()
	waitFor(t, "first bytes", func() bool { return s.Status(d).BytesDownloaded > 0 })
	srv.release()
	waitDone(t, s)
	if n := srv.requests.Load(); n != 1 {
		t.Fatalf("expected 1 transfer for 20 concurrent starts, got %d", n)
	}
	if st := s.Status(d); st.Status != contract.LocalReady {
		t.Fatalf("status = %+v", st)
	}
}

func TestCancelStopsTransferAndKeepsPartialUnverified(t *testing.T) {
	archive, l := buildArchive(t, "./")
	srv := newStallingServer(t, archive, true)
	d := catalogEntry(srv.URL+"/ds.tgz", archive, l)
	root := t.TempDir()
	s := openStore(t, root)

	s.StartDownload(d)
	waitFor(t, "first bytes", func() bool { return s.Status(d).BytesDownloaded > 0 })
	st, ok := s.Cancel(d)
	if !ok || st.Status != contract.LocalDownloading || st.Phase != "cancelling" {
		t.Fatalf("Cancel = %+v, %v", st, ok)
	}
	// A start while cancelling must not launch a second transfer.
	s.StartDownload(d)
	waitDone(t, s)
	select {
	case <-srv.clientAborted:
	case <-time.After(5 * time.Second):
		t.Fatal("the HTTP transfer was not stopped")
	}

	st = s.Status(d)
	half := int64(len(archive) / 2)
	if st.Status != contract.LocalNotDownloaded || !st.Cancelled || st.Error != "" || st.BytesDownloaded != half {
		t.Fatalf("after cancel = %+v", st)
	}
	if _, err := os.Stat(filepath.Join(root, "small", "1")); !os.IsNotExist(err) {
		t.Fatalf("cancelled download was published: %v", err)
	}
	if _, err := s.ReadyPath(d); err == nil {
		t.Fatal("ReadyPath must fail for a cancelled download")
	}
	if info, err := os.Stat(filepath.Join(root, ".tmp", "small@1.part")); err != nil || info.Size() != half {
		t.Fatalf("partial file: %v, %v (want %d bytes kept for resume)", info, err, half)
	}
	if _, ok := s.Cancel(d); ok {
		t.Fatal("second Cancel should report nothing to cancel")
	}
	if n := srv.requests.Load(); n != 1 {
		t.Fatalf("expected 1 transfer, got %d", n)
	}

	// The cancelled state survives a restart.
	s2 := openStore(t, root)
	if st := s2.Status(d); st.Status != contract.LocalNotDownloaded || !st.Cancelled {
		t.Fatalf("after restart = %+v", st)
	}

	// Retry resumes the kept partial file and verifies it.
	srv.release()
	s2.StartDownload(d)
	waitDone(t, s2)
	if st := s2.Status(d); st.Status != contract.LocalReady || st.Cancelled {
		t.Fatalf("after retry = %+v", st)
	}
	if srv.ranged.Load() != 1 {
		t.Fatalf("retry should resume with a Range request (ranged=%d)", srv.ranged.Load())
	}
}

func TestCancelNeverTouchesVerifiedData(t *testing.T) {
	archive, l := buildArchive(t, "./")
	ready := newArchiveServer(t, archive)
	v1 := catalogEntry(ready.URL+"/ds.tgz", archive, l)
	root := t.TempDir()
	s := openStore(t, root)
	s.StartDownload(v1)
	s.Wait()

	// Nothing to cancel for a ready dataset.
	if st, ok := s.Cancel(v1); ok || st.Status != contract.LocalReady {
		t.Fatalf("Cancel(ready) = %+v, %v", st, ok)
	}

	// Cancelling a download of a new version leaves the verified one intact.
	stall := newStallingServer(t, archive, true)
	v2 := v1
	v2.Version = "2"
	v2.Source.URL = stall.URL + "/ds.tgz"
	s.StartDownload(v2)
	waitFor(t, "first bytes", func() bool { return s.Status(v2).BytesDownloaded > 0 })
	if _, ok := s.Cancel(v2); !ok {
		t.Fatal("expected to cancel v2")
	}
	waitDone(t, s)

	if st := s.Status(v1); st.Status != contract.LocalReady {
		t.Fatalf("verified v1 changed: %+v", st)
	}
	path, err := s.ReadyPath(v1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := datasets.Inspect(path); err != nil {
		t.Fatalf("verified files damaged: %v", err)
	}
	if ready.requests.Load() != 1 {
		t.Fatalf("verified dataset was downloaded again (%d requests)", ready.requests.Load())
	}
}

func TestCorruptPartialIsDiscardedAndRetrySucceeds(t *testing.T) {
	archive, l := buildArchive(t, "./")
	srv := newArchiveServer(t, archive)
	d := catalogEntry(srv.URL+"/ds.tgz", archive, l)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	part := filepath.Join(root, ".tmp", "small@1.part")
	if err := os.WriteFile(part, bytes.Repeat([]byte{0xff}, len(archive)/2), 0o644); err != nil {
		t.Fatal(err)
	}
	s := openStore(t, root)
	s.StartDownload(d)
	s.Wait()
	if st := s.Status(d); st.Status != contract.LocalFailed {
		t.Fatalf("corrupt resume should fail verification: %+v", st)
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatal("unverifiable partial file was kept")
	}
	if _, err := os.Stat(filepath.Join(root, "small", "1")); !os.IsNotExist(err) {
		t.Fatal("unverified data was published")
	}

	s.StartDownload(d)
	s.Wait()
	if st := s.Status(d); st.Status != contract.LocalReady {
		t.Fatalf("retry = %+v", st)
	}
}
