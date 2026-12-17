// Package datasets manages persistent, verified local copies of catalog datasets.
package datasets

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"qbench/internal/contract"
)

// Store reports and manages local dataset availability. Implementations must never delete verified
// data because of catalog cache expiry.
type Store interface {
	Status(d contract.CatalogDataset) contract.LocalStatus
	// StartDownload begins (or resumes) fetching a dataset unless it is already ready or downloading.
	StartDownload(d contract.CatalogDataset) contract.LocalStatus
	// Cancel stops an in-flight download. ok is false when there is nothing to cancel; verified data is never touched.
	Cancel(d contract.CatalogDataset) (st contract.LocalStatus, ok bool)
	// ReadyPath returns the verified directory for a ready dataset, re-checking that its files exist.
	ReadyPath(d contract.CatalogDataset) (string, error)
}

var errCancelled = errors.New("download cancelled")

// job is the live state of one in-flight download.
type job struct {
	bytes  atomic.Int64
	total  atomic.Int64 // from Content-Length when the catalog has no size; 0 = unknown
	cancel context.CancelCauseFunc
}

type entry struct {
	ID              string              `json:"id"`
	Version         string              `json:"version"`
	Checksum        string              `json:"checksum"`
	Status          contract.LocalState `json:"status"`
	Phase           string              `json:"phase,omitempty"`
	Cancelled       bool                `json:"cancelled,omitempty"`
	BytesDownloaded int64               `json:"bytesDownloaded,omitempty"`
	TotalBytes      int64               `json:"totalBytes,omitempty"`
	RelPath         string              `json:"path,omitempty"`
	Layout          *Layout             `json:"layout,omitempty"`
	Error           string              `json:"error,omitempty"`
	VerifiedAt      *time.Time          `json:"verifiedAt,omitempty"`
}

type manifestFile struct {
	Entries map[string]*entry `json:"entries"`
}

// FSStore keeps datasets under <root>/<id>/<version>/ and a manifest at <root>/manifest.json.
type FSStore struct {
	root   string
	client *http.Client

	mu      sync.Mutex
	entries map[string]*entry
	active  map[string]*job
	wg      sync.WaitGroup
	ctx     context.Context
	cancel  context.CancelFunc
}

func key(d contract.CatalogDataset) string { return d.ID + "@" + d.Version }

func OpenFSStore(root string, client *http.Client) (*FSStore, error) {
	if client == nil {
		client = &http.Client{Timeout: 0}
	}
	if err := os.MkdirAll(filepath.Join(root, ".tmp"), 0o755); err != nil {
		return nil, err
	}
	s := &FSStore{root: root, client: client, entries: map[string]*entry{}, active: map[string]*job{}}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	raw, err := os.ReadFile(s.manifestPath())
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		var m manifestFile
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, fmt.Errorf("dataset manifest: %w", err)
		}
		if m.Entries != nil {
			s.entries = m.Entries
		}
	}
	for _, e := range s.entries {
		switch e.Status {
		case contract.LocalDownloading:
			if e.Phase == "cancelling" {
				e.Cancelled, e.Error = true, ""
			} else {
				e.Error = "Download was interrupted by a backend restart; start the download again to resume."
			}
			e.Status, e.Phase = contract.LocalNotDownloaded, ""
		case contract.LocalReady:
			if err := s.checkFiles(e); err != nil {
				e.Status, e.Error = contract.LocalFailed, "Local files are missing or changed: "+err.Error()+". Download again."
			}
		}
	}
	return s, s.persistLocked()
}

func (s *FSStore) manifestPath() string { return filepath.Join(s.root, "manifest.json") }

// checkFiles is a cheap existence/size check of the published files, not a re-hash.
func (s *FSStore) checkFiles(e *entry) error {
	dir := filepath.Join(s.root, e.RelPath)
	if _, err := os.Stat(filepath.Join(dir, TestsFile)); err != nil {
		return fmt.Errorf("%s not found", TestsFile)
	}
	if e.Layout != nil {
		if e.Layout.HasDenseVectors {
			if _, err := os.Stat(filepath.Join(dir, VectorsFile)); err != nil {
				return fmt.Errorf("%s not found", VectorsFile)
			}
		}
		if e.Layout.HasSparseVectors {
			if _, err := os.Stat(filepath.Join(dir, SparseVectorsFile)); err != nil {
				return fmt.Errorf("%s not found", SparseVectorsFile)
			}
		}
		if e.Layout.HasPayloads {
			if _, err := os.Stat(filepath.Join(dir, PayloadsFile)); err != nil {
				return fmt.Errorf("%s not found", PayloadsFile)
			}
		}
	} else {
		// Legacy entry without layout: require at least one vector file.
		hasDense := false
		hasSparse := false
		if _, err := os.Stat(filepath.Join(dir, VectorsFile)); err == nil {
			hasDense = true
		}
		if _, err := os.Stat(filepath.Join(dir, SparseVectorsFile)); err == nil {
			hasSparse = true
		}
		if !hasDense && !hasSparse {
			return fmt.Errorf("%s or %s not found", VectorsFile, SparseVectorsFile)
		}
	}
	return nil
}

func (s *FSStore) persistLocked() error {
	raw, err := json.MarshalIndent(manifestFile{Entries: s.entries}, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(s.manifestPath(), raw)
}

func (s *FSStore) persist() {
	if err := s.persistLocked(); err != nil {
		slog.Error("persist dataset manifest", "err", err)
	}
}

func (s *FSStore) Status(d contract.CatalogDataset) contract.LocalStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked(d)
}

func (s *FSStore) statusLocked(d contract.CatalogDataset) contract.LocalStatus {
	e, ok := s.entries[key(d)]
	if !ok {
		return contract.LocalStatus{Status: contract.LocalNotDownloaded, TotalBytes: d.Source.SizeBytes}
	}
	st := contract.LocalStatus{
		Status: e.Status, Phase: e.Phase, BytesDownloaded: e.BytesDownloaded, TotalBytes: e.TotalBytes,
		Cancelled: e.Cancelled, Error: e.Error, VerifiedAt: e.VerifiedAt,
	}
	if j, ok := s.active[key(d)]; ok {
		if e.Phase == "downloading" || e.Phase == "cancelling" {
			st.BytesDownloaded = j.bytes.Load()
		}
		if st.TotalBytes == 0 {
			st.TotalBytes = j.total.Load()
		}
	}
	if e.Status == contract.LocalReady && e.Checksum != d.Source.Checksum {
		st.Status, st.Error = contract.LocalFailed, "The catalog checksum for this dataset version changed; download again."
	}
	return st
}

func (s *FSStore) ReadyPath(d contract.CatalogDataset) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.statusLocked(d)
	if st.Status != contract.LocalReady {
		return "", fmt.Errorf("dataset %s is %s", key(d), st.Status)
	}
	e := s.entries[key(d)]
	if err := s.checkFiles(e); err != nil {
		e.Status, e.Error = contract.LocalFailed, "Local files are missing or changed: "+err.Error()+". Download again."
		s.persist()
		return "", fmt.Errorf("dataset %s: %s", key(d), e.Error)
	}
	return filepath.Join(s.root, e.RelPath), nil
}

func (s *FSStore) StartDownload(d contract.CatalogDataset) contract.LocalStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.statusLocked(d)
	if st.Status == contract.LocalReady || st.Status == contract.LocalDownloading {
		return st
	}
	k := key(d)
	s.entries[k] = &entry{
		ID: d.ID, Version: d.Version, Checksum: d.Source.Checksum, Status: contract.LocalDownloading,
		Phase: "downloading", TotalBytes: d.Source.SizeBytes,
	}
	ctx, cancel := context.WithCancelCause(s.ctx)
	j := &job{cancel: cancel}
	s.active[k] = j
	s.persist()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel(nil)
		layout, err := s.fetch(ctx, d, j)
		s.finish(d, layout, err, context.Cause(ctx))
	}()
	return s.statusLocked(d)
}

func (s *FSStore) Cancel(d contract.CatalogDataset) (contract.LocalStatus, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(d)
	j, e := s.active[k], s.entries[k]
	if j == nil || e == nil || e.Status != contract.LocalDownloading {
		return s.statusLocked(d), false
	}
	if e.Phase != "cancelling" {
		e.BytesDownloaded = j.bytes.Load()
		e.Phase = "cancelling"
		j.cancel(errCancelled)
		s.persist()
	}
	return s.statusLocked(d), true
}

// Wait blocks until in-flight downloads finish.
func (s *FSStore) Wait() { s.wg.Wait() }

// Close interrupts in-flight downloads (they stay resumable) and waits for them to stop.
func (s *FSStore) Close() {
	s.cancel()
	s.wg.Wait()
}

func (s *FSStore) setPhase(d contract.CatalogDataset, phase string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.entries[key(d)]; e != nil && e.Phase != "cancelling" {
		if j := s.active[key(d)]; j != nil {
			e.BytesDownloaded = j.bytes.Load()
		}
		e.Phase = phase
		s.persist()
	}
}

func (s *FSStore) finish(d contract.CatalogDataset, layout *Layout, err, cause error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(d)
	e := s.entries[k]
	if j := s.active[k]; j != nil {
		e.BytesDownloaded = j.bytes.Load()
		if e.TotalBytes == 0 {
			e.TotalBytes = j.total.Load()
		}
	}
	delete(s.active, k)
	e.Phase = ""
	if err != nil && errors.Is(cause, errCancelled) {
		e.Status, e.Cancelled, e.Error = contract.LocalNotDownloaded, true, ""
		slog.Info("dataset download cancelled", "dataset", k, "bytes", e.BytesDownloaded)
	} else if errors.Is(err, context.Canceled) {
		e.Status, e.Error = contract.LocalNotDownloaded, "Download was interrupted by a backend shutdown; start the download again to resume."
	} else if err != nil {
		e.Status, e.Error = contract.LocalFailed, err.Error()
		slog.Warn("dataset download failed", "dataset", k, "err", err)
	} else {
		now := time.Now().UTC()
		e.Status, e.Error, e.VerifiedAt, e.Layout, e.Cancelled = contract.LocalReady, "", &now, layout, false
		e.RelPath = filepath.Join(d.ID, d.Version)
		slog.Info("dataset ready", "dataset", k, "rows", layout.Rows, "dims", layout.Dims)
	}
	s.persist()
}

// fetch downloads, verifies, extracts and publishes a dataset. Cancellation is honoured up to the publish step;
// a cancelled or failed attempt only ever touches files under .tmp, never the published copy.
func (s *FSStore) fetch(ctx context.Context, d contract.CatalogDataset, j *job) (*Layout, error) {
	k := key(d)
	part := filepath.Join(s.root, ".tmp", k+".part")
	if err := s.download(ctx, d, part, j); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.setPhase(d, "verifying")
	if err := verifyChecksum(ctx, part, d.Source.Checksum, d.Source.SizeBytes); err != nil {
		if ctx.Err() == nil {
			// A complete but wrong archive can't be resumed; a cancelled check keeps the part for the next attempt.
			os.Remove(part)
		}
		return nil, err
	}

	s.setPhase(d, "extracting")
	extract := filepath.Join(s.root, ".tmp", k+".extract")
	os.RemoveAll(extract)
	defer os.RemoveAll(extract)
	if err := extractTarGz(ctx, part, extract); err != nil {
		return nil, fmt.Errorf("extract: %w", err)
	}
	dataDir, err := findDataDir(extract)
	if err != nil {
		return nil, err
	}
	layout, err := Inspect(dataDir)
	if err != nil {
		return nil, fmt.Errorf("dataset contents: %w", err)
	}
	if err := checkAgainstCatalog(d, layout); err != nil {
		return nil, err
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := publish(dataDir, filepath.Join(s.root, d.ID, d.Version), filepath.Join(s.root, ".tmp", k+".old")); err != nil {
		return nil, fmt.Errorf("publish: %w", err)
	}
	os.Remove(part)
	return &layout, nil
}

// publish moves a verified directory into place. Any previous copy is moved aside first and restored if the
// rename fails, so there is no window in which a failure leaves neither copy.
func publish(src, final, aside string) error {
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		return err
	}
	os.RemoveAll(aside)
	hadOld := os.Rename(final, aside) == nil
	if err := os.Rename(src, final); err != nil {
		if hadOld {
			os.Rename(aside, final)
		}
		return err
	}
	os.RemoveAll(aside)
	return nil
}

func (s *FSStore) download(ctx context.Context, d contract.CatalogDataset, part string, j *job) error {
	counter := &j.bytes
	var offset int64
	if info, err := os.Stat(part); err == nil {
		offset = info.Size()
	}
	if d.Source.SizeBytes > 0 && offset == d.Source.SizeBytes {
		counter.Store(offset)
		return nil
	}
	if d.Source.SizeBytes > 0 && offset > d.Source.SizeBytes {
		os.Remove(part)
		offset = 0
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.Source.URL, nil)
	if err != nil {
		return err
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	defer resp.Body.Close()
	flags := os.O_CREATE | os.O_WRONLY
	switch {
	case offset > 0 && resp.StatusCode == http.StatusPartialContent:
		flags |= os.O_APPEND
	case resp.StatusCode == http.StatusOK:
		flags |= os.O_TRUNC
		offset = 0
	default:
		return fmt.Errorf("download: unexpected HTTP status %s from %s", resp.Status, d.Source.URL)
	}
	counter.Store(offset)
	if d.Source.SizeBytes == 0 && resp.ContentLength > 0 {
		j.total.Store(offset + resp.ContentLength)
	}
	f, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(f, &countingReader{r: resp.Body, n: counter})
	closeErr := f.Close()
	if copyErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("download interrupted after %d bytes (will resume on retry): %w", counter.Load(), copyErr)
	}
	return closeErr
}

// ctxReader makes long local reads (checksum, extraction) stop promptly on cancellation.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

type countingReader struct {
	r io.Reader
	n *atomic.Int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

func verifyChecksum(ctx context.Context, path, checksum string, size int64) error {
	algo, want, _ := strings.Cut(checksum, ":")
	var h hash.Hash
	switch algo {
	case "md5":
		h = md5.New()
	case "sha256":
		h = sha256.New()
	default:
		return fmt.Errorf("unsupported checksum algorithm %q", algo)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	n, err := io.Copy(h, ctxReader{ctx, f})
	if err != nil {
		return err
	}
	if size > 0 && n != size {
		return fmt.Errorf("size mismatch: got %d bytes, catalog expects %d", n, size)
	}
	sum := h.Sum(nil)
	got := hex.EncodeToString(sum)
	if algo == "md5" {
		got = base64.StdEncoding.EncodeToString(sum)
	}
	if got != want {
		return fmt.Errorf("checksum mismatch: got %s:%s, catalog expects %s", algo, got, checksum)
	}
	return nil
}

func extractTarGz(ctx context.Context, archive, dest string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(ctxReader{ctx, f})
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if name == "." {
			continue
		}
		if filepath.IsAbs(name) || name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) {
			return fmt.Errorf("archive entry %q escapes the destination", hdr.Name)
		}
		target := filepath.Join(dest, name)
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, tr)
			if cerr := out.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		default:
			// Symlinks and other entry types are skipped; benchmark archives contain only regular files.
		}
	}
}

// findDataDir locates the directory holding vectors.npy or sparse_vectors.jsonl (archives may nest it one level deep).
func findDataDir(root string) (string, error) {
	hasVectors := func(dir string) bool {
		if _, err := os.Stat(filepath.Join(dir, VectorsFile)); err == nil {
			return true
		}
		if _, err := os.Stat(filepath.Join(dir, SparseVectorsFile)); err == nil {
			return true
		}
		return false
	}
	if hasVectors(root) {
		return root, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if e.IsDir() {
			if hasVectors(filepath.Join(root, e.Name())) {
				return filepath.Join(root, e.Name()), nil
			}
		}
	}
	return "", fmt.Errorf("archive does not contain %s or %s", VectorsFile, SparseVectorsFile)
}

func checkAgainstCatalog(d contract.CatalogDataset, l Layout) error {
	// Validate dense/sparse vector presence matches catalog.
	hasDenseInCatalog := false
	hasSparseInCatalog := false
	for _, v := range d.Vectors {
		if v.Kind == "dense" {
			hasDenseInCatalog = true
			if v.Dimensions > 0 && int64(v.Dimensions) != l.Dims && l.HasDenseVectors {
				return fmt.Errorf("catalog declares %d dimensions but the archive has %d", v.Dimensions, l.Dims)
			}
		}
		if v.Kind == "sparse" {
			hasSparseInCatalog = true
		}
	}
	if hasDenseInCatalog && !l.HasDenseVectors {
		return fmt.Errorf("catalog declares dense vectors but the archive has no %s", VectorsFile)
	}
	if hasSparseInCatalog && !l.HasSparseVectors {
		return fmt.Errorf("catalog declares sparse vectors but the archive has no %s", SparseVectorsFile)
	}
	if !hasDenseInCatalog && l.HasDenseVectors && len(d.Vectors) == 1 && d.Vectors[0].Kind == "sparse" {
		// Sparse-only catalog should not have dense archive; treat as mismatch.
		return fmt.Errorf("catalog declares sparse-only but archive contains %s", VectorsFile)
	}
	if d.VectorCount > 0 && d.VectorCount != l.Rows {
		return fmt.Errorf("catalog declares %d vectors but the archive has %d", d.VectorCount, l.Rows)
	}
	if d.SupportsFiltering && !l.HasPayloads {
		return fmt.Errorf("catalog marks the dataset filterable but the archive has no %s", PayloadsFile)
	}
	if gt := d.GroundTruth; gt != nil && (gt.Neighbors != l.Neighbors || gt.Filtered != l.Filtered) {
		return fmt.Errorf("catalog ground truth (%d neighbours, filtered=%v) does not match the archive (%d, filtered=%v)",
			gt.Neighbors, gt.Filtered, l.Neighbors, l.Filtered)
	}
	return nil
}

func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-"+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}
