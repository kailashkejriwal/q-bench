// Package bench ingests a dataset into Qdrant, runs the query workload, and scores accuracy.
package bench

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"qbench/internal/contract"
	"qbench/internal/datasets"
	"qbench/internal/qdrant"
)

type ProgressFunc func(done, total int64)

// Ingest uploads every vector (and payload, when present) with point id == row index.
// It handles dense-only, sparse-only, and hybrid layouts using the dataset vector declarations.
func Ingest(ctx context.Context, c *qdrant.Client, collection, dir string, layout datasets.Layout, batch, parallel int, progress ProgressFunc) (int64, error) {
	return IngestWithVectors(ctx, c, collection, dir, layout, nil, batch, parallel, progress)
}

// IngestWithVectors is the vector-aware ingest that uses named vectors for sparse/hybrid.
func IngestWithVectors(ctx context.Context, c *qdrant.Client, collection, dir string, layout datasets.Layout, vectors []contract.DatasetVector, batch, parallel int, progress ProgressFunc) (int64, error) {
	// Determine mode from layout and vector declarations.
	isDenseOnly := layout.HasDenseVectors && !layout.HasSparseVectors
	isSparseOnly := !layout.HasDenseVectors && layout.HasSparseVectors
	isHybrid := layout.HasDenseVectors && layout.HasSparseVectors

	var vr *datasets.VectorReader
	var sr *datasets.SparseVectorReader
	var err error
	if layout.HasDenseVectors {
		if vr, err = datasets.OpenVectors(filepath.Join(dir, datasets.VectorsFile)); err != nil {
			return 0, err
		}
		defer vr.Close()
	}
	if layout.HasSparseVectors {
		if sr, err = datasets.OpenSparseVectors(filepath.Join(dir, datasets.SparseVectorsFile)); err != nil {
			return 0, err
		}
		defer sr.Close()
	}
	var pr *datasets.PayloadReader
	if layout.HasPayloads {
		if pr, err = datasets.OpenPayloads(filepath.Join(dir, datasets.PayloadsFile)); err != nil {
			return 0, err
		}
		defer pr.Close()
	}

	// Resolve vector names for named-vector collections.
	var denseName, sparseName string
	if len(vectors) == 1 {
		if vectors[0].Kind == "dense" {
			denseName = vectors[0].Name
		} else if vectors[0].Kind == "sparse" {
			sparseName = vectors[0].Name
		}
	} else if len(vectors) == 2 {
		for _, v := range vectors {
			if v.Kind == "dense" {
				denseName = v.Name
			}
			if v.Kind == "sparse" {
				sparseName = v.Name
			}
		}
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	batches := make(chan []qdrant.Point, parallel)
	var done atomic.Int64
	var firstErr error
	var errOnce sync.Once
	fail := func(err error) {
		errOnce.Do(func() { firstErr = err; cancel() })
	}

	var wg sync.WaitGroup
	for range parallel {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for b := range batches {
				if err := c.Upsert(ctx, collection, b); err != nil {
					fail(fmt.Errorf("upsert points %d..%d: %w", b[0].ID, b[len(b)-1].ID, err))
					return
				}
				progress(done.Add(int64(len(b))), layout.Rows)
			}
		}()
	}

	func() {
		defer close(batches)
		for id := int64(0); id < layout.Rows; {
			b := make([]qdrant.Point, 0, batch)
			for ; id < layout.Rows && len(b) < batch; id++ {
				var pointVector any
				switch {
				case isDenseOnly:
					vec := make([]float32, vr.H.Cols)
					if err := vr.Next(vec); err != nil {
						fail(err)
						return
					}
					// Dense-only uses unnamed vector for backward compatibility.
					pointVector = vec
				case isSparseOnly:
					sv, err := sr.Next()
					if err != nil {
						fail(err)
						return
					}
					// Sparse-only uses named sparse vector.
					pointVector = map[string]any{sparseName: qdrant.SparseVector{Indices: sv.Indices, Values: sv.Values}}
				case isHybrid:
					vec := make([]float32, vr.H.Cols)
					if err := vr.Next(vec); err != nil {
						fail(err)
						return
					}
					sv, err := sr.Next()
					if err != nil {
						fail(err)
						return
					}
					pointVector = map[string]any{
						denseName:  vec,
						sparseName: qdrant.SparseVector{Indices: sv.Indices, Values: sv.Values},
					}
				}
				p := qdrant.Point{ID: id, Vector: pointVector}
				if pr != nil {
					payload, err := pr.Next()
					if err != nil {
						fail(fmt.Errorf("payload for point %d: %w", id, err))
						return
					}
					p.Payload = payload
				}
				b = append(b, p)
			}
			select {
			case batches <- b:
			case <-ctx.Done():
				return
			}
		}
	}()
	wg.Wait()
	if firstErr != nil {
		return done.Load(), firstErr
	}
	return done.Load(), ctx.Err()
}

// WaitIndexed polls until the collection is green with no pending optimizations.
func WaitIndexed(ctx context.Context, c *qdrant.Client, collection string, timeout time.Duration, tick func(qdrant.CollectionInfo)) (qdrant.CollectionInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		info, err := c.Collection(ctx, collection)
		if err == nil {
			tick(info)
			if info.Status == "green" && info.OptimizerStatus == "ok" {
				return info, nil
			}
		}
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return info, fmt.Errorf("collection not indexed within %s (status %q)", timeout, info.Status)
			}
			return info, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// QueryBody builds the Query API request for one test query.
// For backward compatibility, it assumes dense mode when vectors is nil.
func QueryBody(q datasets.TestQuery, query map[string]any, filtered, quantized bool) (map[string]any, error) {
	return QueryBodyForMode(q, query, filtered, quantized, "dense", nil)
}

// QueryBodyForMode builds the Query API request with sparse/hybrid support.
func QueryBodyForMode(q datasets.TestQuery, query map[string]any, filtered, quantized bool, queryType string, vectors []contract.DatasetVector) (map[string]any, error) {
	params := map[string]any{}
	if v, ok := query["hnsw_ef"]; ok {
		params["hnsw_ef"] = v
	}
	if v, ok := query["exact"]; ok {
		params["exact"] = v
	}
	if quantized {
		quant := map[string]any{}
		if v, ok := query["quantization_rescore"]; ok {
			quant["rescore"] = v
		}
		if v, ok := query["quantization_oversampling"]; ok {
			quant["oversampling"] = v
		}
		if len(quant) > 0 {
			params["quantization"] = quant
		}
	}

	// Resolve vector names.
	var denseName, sparseName string
	for _, v := range vectors {
		if v.Kind == "dense" {
			denseName = v.Name
		}
		if v.Kind == "sparse" {
			sparseName = v.Name
		}
	}
	// Fallback names for datasets without explicit vector metadata.
	if denseName == "" {
		denseName = "dense"
	}
	if sparseName == "" {
		sparseName = "sparse"
	}

	var body map[string]any
	switch queryType {
	case "sparse":
		sv := q.GetSparseQuery()
		if sv == nil {
			return nil, fmt.Errorf("sparse query vector is missing")
		}
		body = map[string]any{
			"query":        map[string]any{"indices": sv.Indices, "values": sv.Values},
			"using":        sparseName,
			"limit":        query["top_k"],
			"with_payload": false,
			"params":       params,
		}
	case "hybrid":
		if len(q.Query) == 0 {
			return nil, fmt.Errorf("hybrid query requires dense vector")
		}
		sv := q.GetSparseQuery()
		if sv == nil {
			return nil, fmt.Errorf("hybrid query requires sparse vector")
		}
		prefetchLimit := 100
		if v, ok := query["prefetch_limit"]; ok {
			if n, ok := v.(int64); ok {
				prefetchLimit = int(n)
			} else if n, ok := v.(float64); ok {
				prefetchLimit = int(n)
			} else if n, ok := v.(int); ok {
				prefetchLimit = n
			}
		}
		fusion := "rrf"
		if v, ok := query["fusion"]; ok {
			if s, ok := v.(string); ok {
				fusion = s
			}
		}
		prefetch := []map[string]any{
			{"query": q.Query, "using": denseName, "limit": prefetchLimit},
			{"query": map[string]any{"indices": sv.Indices, "values": sv.Values}, "using": sparseName, "limit": prefetchLimit},
		}
		// Apply filter to prefetches if filtered, per PRD consistency requirement.
		if filtered {
			f, err := ToQdrantFilter(q.Conditions)
			if err != nil {
				return nil, err
			}
			if f != nil {
				for i := range prefetch {
					prefetch[i]["filter"] = f
				}
			}
		}
		body = map[string]any{
			"prefetch":     prefetch,
			"query":        map[string]any{"fusion": fusion},
			"limit":        query["top_k"],
			"with_payload": false,
			"params":       params,
		}
	default: // dense
		body = map[string]any{"query": q.Query, "limit": query["top_k"], "with_payload": false, "params": params}
	}

	if filtered {
		f, err := ToQdrantFilter(q.Conditions)
		if err != nil {
			return nil, err
		}
		if f != nil {
			// For hybrid, filter already applied to prefetches but also set top-level for fused result.
			body["filter"] = f
		}
	}
	return body, nil
}

type QueryResult struct {
	Done    bool // false when the query was never sent (cancelled run)
	IDs     []int64
	Latency time.Duration
	Err     error
}

// Search runs queries with the given parallelism and records per-query latency.
func Search(ctx context.Context, c *qdrant.Client, collection string, bodies []map[string]any, parallel int, progress ProgressFunc) ([]QueryResult, time.Duration) {
	results := make([]QueryResult, len(bodies))
	var next, done atomic.Int64
	var wg sync.WaitGroup
	start := time.Now()
	for range parallel {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := next.Add(1) - 1
				if i >= int64(len(bodies)) || ctx.Err() != nil {
					return
				}
				t := time.Now()
				ids, err := c.Query(ctx, collection, bodies[i])
				results[i] = QueryResult{Done: true, IDs: ids, Latency: time.Since(t), Err: err}
				progress(done.Add(1), int64(len(bodies)))
			}
		}()
	}
	wg.Wait()
	return results, time.Since(start)
}

func Summarize(results []QueryResult, elapsed time.Duration, parallel int) contract.BenchmarkResult {
	r := contract.BenchmarkResult{Parallel: parallel, DurationSeconds: elapsed.Seconds()}
	var lat []float64
	for _, q := range results {
		switch {
		case !q.Done:
		case q.Err != nil:
			r.Errors++
		default:
			lat = append(lat, float64(q.Latency.Nanoseconds())/1e6)
		}
	}
	r.Queries = int64(len(lat))
	if elapsed > 0 {
		r.ThroughputQPS = float64(r.Queries) / elapsed.Seconds()
	}
	if len(lat) == 0 {
		return r
	}
	slices.Sort(lat)
	var sum float64
	for _, l := range lat {
		sum += l
	}
	pct := func(p float64) float64 { return lat[min(len(lat)-1, int(math.Ceil(p*float64(len(lat))))-1)] }
	r.Latency = contract.LatencySummary{
		Count: int64(len(lat)), MeanMs: sum / float64(len(lat)),
		P50Ms: pct(0.50), P95Ms: pct(0.95), P99Ms: pct(0.99), MaxMs: lat[len(lat)-1],
	}
	return r
}

// Score computes mean recall@k and binary-relevance NDCG@k against exact neighbours. It refuses to
// score when the ground truth cannot validly judge this run.
func Score(tests []datasets.TestQuery, results []QueryResult, k int, filteredRun bool) contract.Accuracy {
	if len(tests) == 0 {
		return contract.Accuracy{Reason: "The dataset has no test queries with ground truth."}
	}
	gtFiltered, depth := false, 0
	for _, t := range tests {
		gtFiltered = gtFiltered || t.Filtered()
		depth = max(depth, len(t.ClosestIDs))
	}
	if gtFiltered && !filteredRun {
		return contract.Accuracy{Reason: "The dataset's ground truth was computed with filter conditions, so a non-filtered run cannot be scored against it."}
	}
	if !gtFiltered && filteredRun {
		return contract.Accuracy{Reason: "The dataset's ground truth was computed without filters, so a filtered run cannot be scored against it."}
	}
	if depth < k {
		return contract.Accuracy{Reason: fmt.Sprintf("Ground truth stores at most %d neighbours per query; top_k=%d exceeds it.", depth, k)}
	}
	var recallSum, ndcgSum float64
	var scored, skipped int64
	for i, t := range tests {
		r := results[i]
		gt := t.ClosestIDs[:min(k, len(t.ClosestIDs))]
		if !r.Done || r.Err != nil || len(gt) == 0 {
			skipped++
			continue
		}
		truth := make(map[int64]struct{}, len(gt))
		for _, id := range gt {
			truth[id] = struct{}{}
		}
		var hits int
		var dcg, idcg float64
		for rank, id := range r.IDs[:min(k, len(r.IDs))] {
			if _, ok := truth[id]; ok {
				hits++
				dcg += 1 / math.Log2(float64(rank)+2)
			}
		}
		for rank := range len(gt) {
			idcg += 1 / math.Log2(float64(rank)+2)
		}
		recallSum += float64(hits) / float64(len(gt))
		ndcgSum += dcg / idcg
		scored++
	}
	if scored == 0 {
		return contract.Accuracy{Reason: "No queries succeeded, so accuracy could not be computed."}
	}
	recall, ndcg := recallSum/float64(scored), ndcgSum/float64(scored)
	return contract.Accuracy{Available: true, K: k, Queries: scored, Skipped: skipped, MeanRecall: &recall, MeanNDCG: &ndcg}
}
