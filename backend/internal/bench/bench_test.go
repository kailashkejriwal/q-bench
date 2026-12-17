package bench

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"testing"
	"time"

	"qbench/internal/datasets"
)

func parse(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestToQdrantFilter(t *testing.T) {
	cases := []struct{ in, want string }{
		{`{"and":[{"a":{"match":{"value":53}}}]}`, `{"must":[{"key":"a","match":{"value":53}}]}`},
		{`{"or":[{"a":{"match":{"value":"x"}}},{"b":{"match":{"value":"y"}}}]}`,
			`{"should":[{"key":"a","match":{"value":"x"}},{"key":"b","match":{"value":"y"}}]}`},
		{`{"and":[{"a":{"range":{"gt":0.1,"lt":0.9}}}]}`, `{"must":[{"key":"a","range":{"gt":0.1,"lt":0.9}}]}`},
		{`{"and":[{"loc":{"geo":{"lat":1.5,"lon":2.5,"radius":1000}}}]}`,
			`{"must":[{"key":"loc","geo_radius":{"center":{"lat":1.5,"lon":2.5},"radius":1000}}]}`},
		{`{"and":[{"or":[{"a":{"match":{"value":1}}}]}]}`, `{"must":[{"should":[{"key":"a","match":{"value":1}}]}]}`},
	}
	for _, c := range cases {
		got, err := ToQdrantFilter(parse(t, c.in))
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if !reflect.DeepEqual(got, parse(t, c.want)) {
			gj, _ := json.Marshal(got)
			t.Errorf("%s\n got %s\nwant %s", c.in, gj, c.want)
		}
	}
	if f, err := ToQdrantFilter(map[string]any{}); f != nil || err != nil {
		t.Errorf("empty conditions: %v %v", f, err)
	}
	for _, bad := range []string{`{"not":[]}`, `{"and":{}}`, `{"and":[{"a":{"near":1}}]}`, `{"and":[{"a":{"match":{},"range":{}}}]}`} {
		if _, err := ToQdrantFilter(parse(t, bad)); err == nil {
			t.Errorf("%s: expected error", bad)
		}
	}
}

func TestQueryBody(t *testing.T) {
	q := datasets.TestQuery{Query: []float32{1, 2}, Conditions: parse(t, `{"and":[{"a":{"match":{"value":1}}}]}`)}
	params := map[string]any{"top_k": int64(10), "hnsw_ef": int64(64), "exact": false, "quantization_rescore": true, "quantization_oversampling": 2.0}

	b, err := QueryBody(q, params, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if b["limit"] != int64(10) || b["filter"] == nil {
		t.Fatalf("body = %v", b)
	}
	p := b["params"].(map[string]any)
	if p["hnsw_ef"] != int64(64) || p["quantization"] == nil {
		t.Fatalf("params = %v", p)
	}

	b, _ = QueryBody(q, params, false, false)
	if _, ok := b["filter"]; ok {
		t.Fatal("unfiltered run must not send a filter")
	}
	if _, ok := b["params"].(map[string]any)["quantization"]; ok {
		t.Fatal("quantization params sent for a non-quantized collection")
	}
}

func tests(gts ...[]int64) []datasets.TestQuery {
	out := make([]datasets.TestQuery, len(gts))
	for i, gt := range gts {
		out[i] = datasets.TestQuery{ClosestIDs: gt}
	}
	return out
}

func ok(ids ...int64) QueryResult {
	return QueryResult{Done: true, IDs: ids, Latency: time.Millisecond}
}

func approx(t *testing.T, name string, got *float64, want float64) {
	t.Helper()
	if got == nil || math.Abs(*got-want) > 1e-9 {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

func TestScore(t *testing.T) {
	ts := tests([]int64{1, 2, 3, 4}, []int64{5, 6, 7, 8})
	a := Score(ts, []QueryResult{ok(1, 2), ok(6, 9)}, 2, false)
	if !a.Available || a.K != 2 || a.Queries != 2 {
		t.Fatalf("accuracy = %+v", a)
	}
	// Query 1: both exact neighbours at ranks 1-2. Query 2: exact top-2 is {5,6}; one hit (6) at rank 1.
	approx(t, "recall", a.MeanRecall, (1+0.5)/2)
	idcg := 1 + 1/math.Log2(3)
	approx(t, "ndcg", a.MeanNDCG, (1+1/idcg)/2)
}

func TestScoreNDCGRanks(t *testing.T) {
	ts := tests([]int64{1, 2})
	idcg := 1 + 1/math.Log2(3)
	a := Score(ts, []QueryResult{ok(9, 1)}, 2, false) // hit at rank 2 only
	approx(t, "recall", a.MeanRecall, 0.5)
	approx(t, "ndcg", a.MeanNDCG, (1/math.Log2(3))/idcg)
}

func TestScoreFilteredGroundTruthDepth(t *testing.T) {
	ts := tests([]int64{1, 2, 3}, []int64{4}, []int64{})
	for i := range ts {
		ts[i].Conditions = map[string]any{"and": []any{}}
	}
	a := Score(ts, []QueryResult{ok(1, 2, 3), ok(4), ok()}, 3, true)
	if !a.Available || a.Queries != 2 || a.Skipped != 1 {
		t.Fatalf("accuracy = %+v", a)
	}
	approx(t, "recall", a.MeanRecall, 1) // the second query only has one valid neighbour
}

func TestScoreRefusesInvalidComparisons(t *testing.T) {
	filtered := tests([]int64{1, 2})
	filtered[0].Conditions = map[string]any{"and": []any{}}
	if a := Score(filtered, []QueryResult{ok(1)}, 1, false); a.Available || a.Reason == "" {
		t.Errorf("unfiltered run scored against filtered ground truth: %+v", a)
	}
	if a := Score(tests([]int64{1}), []QueryResult{ok(1)}, 1, true); a.Available {
		t.Errorf("filtered run scored against unfiltered ground truth: %+v", a)
	}
	if a := Score(tests([]int64{1, 2}), []QueryResult{ok(1, 2)}, 10, false); a.Available {
		t.Errorf("top_k beyond ground-truth depth was scored: %+v", a)
	}
	if a := Score(nil, nil, 10, false); a.Available {
		t.Errorf("scored without ground truth: %+v", a)
	}
	failed := []QueryResult{{Done: true, Err: errors.New("boom")}}
	if a := Score(tests([]int64{1}), failed, 1, false); a.Available {
		t.Errorf("scored with only failed queries: %+v", a)
	}
}

func TestSummarize(t *testing.T) {
	var rs []QueryResult
	for i := 1; i <= 100; i++ {
		rs = append(rs, QueryResult{Done: true, Latency: time.Duration(i) * time.Millisecond})
	}
	rs = append(rs, QueryResult{Done: true, Err: errors.New("x")}, QueryResult{})
	s := Summarize(rs, 2*time.Second, 4)
	if s.Queries != 100 || s.Errors != 1 || s.Parallel != 4 || s.ThroughputQPS != 50 {
		t.Fatalf("summary = %+v", s)
	}
	l := s.Latency
	if l.P50Ms != 50 || l.P95Ms != 95 || l.P99Ms != 99 || l.MaxMs != 100 || l.MeanMs != 50.5 {
		t.Fatalf("latency = %+v", l)
	}
}
