package datasets

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"strconv"
)

// Qdrant benchmark archives (ann-filtered-benchmark) contain:
//
//	vectors.npy    float32 matrix, shape (N, D); row i is point id i
//	payloads.jsonl optional; line i is the payload of point i
//	tests.jsonl    one query per line: {"query":[...],"conditions":{...},"closest_ids":[...],"closest_scores":[...]}
const (
	VectorsFile       = "vectors.npy"
	SparseVectorsFile = "sparse_vectors.jsonl"
	PayloadsFile      = "payloads.jsonl"
	TestsFile         = "tests.jsonl"
)

type NpyHeader struct {
	Rows, Cols int64
	DataOffset int64
	Descr      string // e.g. "<f4" or "<f2"
}

var (
	descrRe   = regexp.MustCompile(`'descr':\s*'([^']+)'`)
	fortranRe = regexp.MustCompile(`'fortran_order':\s*(True|False)`)
	shapeRe   = regexp.MustCompile(`'shape':\s*\((\d+),\s*(\d+),?\s*\)`)
)

// ReadNpyHeader parses a .npy header and accepts only little-endian float32, C-ordered 2-D arrays.
func ReadNpyHeader(r io.Reader) (NpyHeader, error) {
	var h NpyHeader
	pre := make([]byte, 8)
	if _, err := io.ReadFull(r, pre); err != nil {
		return h, fmt.Errorf("npy: %w", err)
	}
	if !bytes.Equal(pre[:6], []byte("\x93NUMPY")) {
		return h, errors.New("npy: bad magic")
	}
	var headerLen int64
	switch pre[6] {
	case 1:
		b := make([]byte, 2)
		if _, err := io.ReadFull(r, b); err != nil {
			return h, fmt.Errorf("npy: %w", err)
		}
		headerLen, h.DataOffset = int64(binary.LittleEndian.Uint16(b)), 10
	case 2, 3:
		b := make([]byte, 4)
		if _, err := io.ReadFull(r, b); err != nil {
			return h, fmt.Errorf("npy: %w", err)
		}
		headerLen, h.DataOffset = int64(binary.LittleEndian.Uint32(b)), 12
	default:
		return h, fmt.Errorf("npy: unsupported version %d", pre[6])
	}
	header := make([]byte, headerLen)
	if _, err := io.ReadFull(r, header); err != nil {
		return h, fmt.Errorf("npy: %w", err)
	}
	h.DataOffset += headerLen
	descr := descrRe.FindSubmatch(header)
	if descr == nil || (string(descr[1]) != "<f4" && string(descr[1]) != "<f2") {
		return h, fmt.Errorf("npy: only little-endian float32 ('<f4') and float16 ('<f2') are supported, got %q", string(descr[1]))
	}
	h.Descr = string(descr[1])
	if f := fortranRe.FindSubmatch(header); f == nil || string(f[1]) != "False" {
		return h, errors.New("npy: fortran-ordered arrays are not supported")
	}
	shape := shapeRe.FindSubmatch(header)
	if shape == nil {
		return h, errors.New("npy: expected a 2-D shape")
	}
	h.Rows, _ = strconv.ParseInt(string(shape[1]), 10, 64)
	h.Cols, _ = strconv.ParseInt(string(shape[2]), 10, 64)
	return h, nil
}

// VectorReader streams rows of a float32 or float16 .npy matrix, converting float16 to float32.
type VectorReader struct {
	f   *os.File
	br  *bufio.Reader
	H   NpyHeader
	row int64
	buf []byte
}

func OpenVectors(path string) (*VectorReader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	h, err := ReadNpyHeader(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	if _, err := f.Seek(h.DataOffset, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	bytesPerElem := 4
	if h.Descr == "<f2" {
		bytesPerElem = 2
	}
	return &VectorReader{f: f, br: bufio.NewReaderSize(f, 1<<20), H: h, buf: make([]byte, bytesPerElem*int(h.Cols))}, nil
}

// Next reads the next row into dst (len Cols). It returns io.EOF after the last row.
func (v *VectorReader) Next(dst []float32) error {
	if v.row >= v.H.Rows {
		return io.EOF
	}
	if _, err := io.ReadFull(v.br, v.buf); err != nil {
		return fmt.Errorf("npy row %d: %w", v.row, err)
	}
	if v.H.Descr == "<f2" {
		for i := range dst {
			dst[i] = float16ToFloat32(binary.LittleEndian.Uint16(v.buf[2*i:]))
		}
	} else {
		for i := range dst {
			dst[i] = math.Float32frombits(binary.LittleEndian.Uint32(v.buf[4*i:]))
		}
	}
	v.row++
	return nil
}

// float16ToFloat32 converts IEEE 754 binary16 to float32.
func float16ToFloat32(bits uint16) float32 {
	sign := uint32(bits>>15) & 0x1
	exp := uint32(bits>>10) & 0x1F
	frac := uint32(bits) & 0x3FF
	var f uint32
	switch exp {
	case 0:
		if frac == 0 {
			f = sign << 31
		} else {
			// Subnormal: normalize
			e := -14
			for frac&0x400 == 0 {
				frac <<= 1
				e--
			}
			frac &= 0x3FF
			f = (sign << 31) | (uint32(e+127) << 23) | (frac << 13)
		}
	case 31:
		// Inf/NaN
		f = (sign << 31) | (0xFF << 23) | (frac << 13)
	default:
		f = (sign << 31) | ((exp + 112) << 23) | (frac << 13)
	}
	return math.Float32frombits(f)
}

func (v *VectorReader) Close() error { return v.f.Close() }

type SparseVector struct {
	Indices []uint32  `json:"indices"`
	Values  []float32 `json:"values"`
}

type TestQuery struct {
	Query         []float32      `json:"query,omitempty"`
	SparseQuery   *SparseVector  `json:"sparse_query,omitempty"`
	SparseQueryAlt *SparseVector `json:"sparseQuery,omitempty"` // camelCase alias for compatibility
	Conditions    map[string]any `json:"conditions"`
	ClosestIDs    []int64        `json:"closest_ids"`
	ClosestScores []float64      `json:"closest_scores"`
}

func (t TestQuery) Filtered() bool { return len(t.Conditions) > 0 }

// DenseQuery returns the dense query vector if present.
func (t TestQuery) DenseQuery() []float32 { return t.Query }

// HasSparseQuery reports whether a sparse query component exists.
func (t TestQuery) HasSparseQuery() bool {
	if t.SparseQuery != nil {
		return true
	}
	return t.SparseQueryAlt != nil
}

// GetSparseQuery returns the sparse query vector, handling both snake and camel case fields.
func (t TestQuery) GetSparseQuery() *SparseVector {
	if t.SparseQuery != nil {
		return t.SparseQuery
	}
	return t.SparseQueryAlt
}

// ReadTests reads up to limit queries (0 = all).
func ReadTests(path string, limit int) ([]TestQuery, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []TestQuery
	err = eachLine(f, func(i int, line []byte) (bool, error) {
		var q TestQuery
		if err := json.Unmarshal(line, &q); err != nil {
			return false, fmt.Errorf("%s line %d: %w", TestsFile, i+1, err)
		}
		out = append(out, q)
		return limit == 0 || len(out) < limit, nil
	})
	return out, err
}

// PayloadReader streams payload lines aligned with vector rows.
type PayloadReader struct {
	f  *os.File
	br *bufio.Reader
	n  int
}

func OpenPayloads(path string) (*PayloadReader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	return &PayloadReader{f: f, br: bufio.NewReaderSize(f, 1<<20)}, nil
}

func (p *PayloadReader) Next() (json.RawMessage, error) {
	line, err := readLine(p.br)
	if err != nil {
		return nil, err
	}
	p.n++
	if !json.Valid(line) {
		return nil, fmt.Errorf("%s line %d: invalid JSON", PayloadsFile, p.n)
	}
	return json.RawMessage(line), nil
}

func (p *PayloadReader) Close() error { return p.f.Close() }

// SparseVectorReader streams sparse vectors aligned with point ids.
type SparseVectorReader struct {
	f  *os.File
	br *bufio.Reader
	n  int64
}

func OpenSparseVectors(path string) (*SparseVectorReader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	return &SparseVectorReader{f: f, br: bufio.NewReaderSize(f, 1<<20)}, nil
}

func (s *SparseVectorReader) Next() (SparseVector, error) {
	line, err := readLine(s.br)
	if err != nil {
		return SparseVector{}, err
	}
	s.n++
	var v SparseVector
	if err := json.Unmarshal(line, &v); err != nil {
		return SparseVector{}, fmt.Errorf("%s line %d: %w", SparseVectorsFile, s.n, err)
	}
	if err := ValidateSparseVector(v); err != nil {
		return SparseVector{}, fmt.Errorf("%s line %d: %w", SparseVectorsFile, s.n, err)
	}
	return v, nil
}

func (s *SparseVectorReader) Close() error { return s.f.Close() }

func ValidateSparseVector(v SparseVector) error {
	if len(v.Indices) != len(v.Values) {
		return fmt.Errorf("sparse vector has %d indices but %d values", len(v.Indices), len(v.Values))
	}
	if len(v.Indices) == 0 {
		return errors.New("sparse vector must have at least one entry")
	}
	seen := map[uint32]bool{}
	for i, idx := range v.Indices {
		if seen[idx] {
			return fmt.Errorf("sparse vector has duplicate index %d", idx)
		}
		seen[idx] = true
		if i > 0 && v.Indices[i] <= v.Indices[i-1] {
			return fmt.Errorf("sparse vector indices must be strictly increasing")
		}
		val := v.Values[i]
		if math.IsNaN(float64(val)) || math.IsInf(float64(val), 0) {
			return fmt.Errorf("sparse vector value at index %d is not finite", idx)
		}
	}
	return nil
}

func eachLine(r io.Reader, fn func(i int, line []byte) (bool, error)) error {
	br := bufio.NewReaderSize(r, 1<<20)
	for i := 0; ; i++ {
		line, err := readLine(br)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		more, err := fn(i, line)
		if err != nil || !more {
			return err
		}
	}
}

func readLine(br *bufio.Reader) ([]byte, error) {
	for {
		line, err := br.ReadBytes('\n')
		line = bytes.TrimSpace(line)
		if len(line) > 0 {
			return line, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// Layout describes a verified, extracted dataset directory.
type Layout struct {
	Rows             int64 `json:"rows"`
	Dims             int64 `json:"dims"`
	HasPayloads      bool  `json:"hasPayloads"`
	HasDenseVectors  bool  `json:"hasDenseVectors,omitempty"`
	HasSparseVectors bool  `json:"hasSparseVectors,omitempty"`
	SparseCount      int64 `json:"sparseCount,omitempty"`
	Tests            int   `json:"tests,omitempty"`
	// Neighbors is the maximum ground-truth depth across test queries. Filtered queries can have fewer
	// exact neighbours when the filter matches fewer points.
	Neighbors int  `json:"groundTruthNeighbors"`
	Filtered  bool `json:"groundTruthFiltered"`
}

// Inspect fully checks a dataset directory, scanning every test query. Used once at download verification.
func Inspect(dir string) (Layout, error) {
	l, err := InspectVectors(dir)
	if err != nil {
		return l, err
	}
	f, err := os.Open(dir + "/" + TestsFile)
	if err != nil {
		return l, err
	}
	defer f.Close()
	err = eachLine(f, func(i int, line []byte) (bool, error) {
		var q TestQuery
		if err := json.Unmarshal(line, &q); err != nil {
			return false, fmt.Errorf("%s line %d: %w", TestsFile, i+1, err)
		}
		// Validate query vectors against available point vectors.
		if l.HasDenseVectors {
			if len(q.Query) > 0 && int64(len(q.Query)) != l.Dims {
				return false, fmt.Errorf("%s line %d: query has %d dims, vectors have %d", TestsFile, i+1, len(q.Query), l.Dims)
			}
		}
		if l.HasSparseVectors {
			if q.HasSparseQuery() {
				if err := ValidateSparseVector(*q.GetSparseQuery()); err != nil {
					return false, fmt.Errorf("%s line %d: sparse query invalid: %w", TestsFile, i+1, err)
				}
			}
		}
		// When both vector types present, hybrid datasets should provide both query forms for hybrid queries,
		// but single-mode queries may only include one. We don't enforce both here.
		for _, id := range q.ClosestIDs {
			if id < 0 || id >= l.Rows {
				return false, fmt.Errorf("%s line %d: neighbour id %d is out of range", TestsFile, i+1, id)
			}
		}
		l.Tests++
		l.Neighbors = max(l.Neighbors, len(q.ClosestIDs))
		l.Filtered = l.Filtered || q.Filtered()
		return true, nil
	})
	if err == nil && l.Tests == 0 {
		err = fmt.Errorf("%s is empty", TestsFile)
	}
	return l, err
}

// InspectVectors checks vectors.npy and payload presence without reading test queries.
func InspectVectors(dir string) (Layout, error) {
	var l Layout
	// Dense vectors are optional for sparse-only datasets.
	if _, err := os.Stat(dir + "/" + VectorsFile); err == nil {
		f, err := os.Open(dir + "/" + VectorsFile)
		if err != nil {
			return l, err
		}
		h, err := ReadNpyHeader(f)
		if err == nil {
			var info os.FileInfo
			elemBytes := int64(4)
			if h.Descr == "<f2" {
				elemBytes = 2
			}
			if info, err = f.Stat(); err == nil && info.Size() < h.DataOffset+h.Rows*h.Cols*elemBytes {
				err = fmt.Errorf("%s is truncated", VectorsFile)
			}
		}
		f.Close()
		if err != nil {
			return l, err
		}
		l.Rows, l.Dims = h.Rows, h.Cols
		l.HasDenseVectors = true
	}
	// Sparse vectors are optional for dense-only datasets.
	if _, err := os.Stat(dir + "/" + SparseVectorsFile); err == nil {
		f, err := os.Open(dir + "/" + SparseVectorsFile)
		if err != nil {
			return l, err
		}
		var count int64
		err = eachLine(f, func(i int, line []byte) (bool, error) {
			var v SparseVector
			if err := json.Unmarshal(line, &v); err != nil {
				return false, fmt.Errorf("%s line %d: %w", SparseVectorsFile, i+1, err)
			}
			if err := ValidateSparseVector(v); err != nil {
				return false, fmt.Errorf("%s line %d: %w", SparseVectorsFile, i+1, err)
			}
			count++
			return true, nil
		})
		f.Close()
		if err != nil {
			return l, err
		}
		l.SparseCount = count
		l.HasSparseVectors = true
		if !l.HasDenseVectors {
			l.Rows = count
		} else if l.Rows != count {
			return l, fmt.Errorf("dense vectors have %d rows but sparse vectors have %d", l.Rows, count)
		}
	}
	if !l.HasDenseVectors && !l.HasSparseVectors {
		return l, fmt.Errorf("dataset must contain %s or %s", VectorsFile, SparseVectorsFile)
	}
	if _, err := os.Stat(dir + "/" + PayloadsFile); err == nil {
		l.HasPayloads = true
	}
	return l, nil
}
