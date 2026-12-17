// Package qdrant is a minimal Qdrant REST client covering what the benchmark needs.
package qdrant

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

type Client struct {
	base string
	http *http.Client
}

func New(baseURL string) *Client {
	return &Client{base: baseURL, http: &http.Client{
		Timeout:   5 * time.Minute,
		Transport: &http.Transport{MaxIdleConnsPerHost: 64, MaxConnsPerHost: 64},
	}}
}

type apiError struct {
	Status int
	Body   string
}

func (e *apiError) Error() string { return fmt.Sprintf("qdrant HTTP %d: %s", e.Status, e.Body) }

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, r)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		if len(raw) > 2000 {
			raw = raw[:2000]
		}
		return &apiError{Status: resp.StatusCode, Body: string(raw)}
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// WaitReady polls until Qdrant answers, returning its version.
func (c *Client) WaitReady(ctx context.Context, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var lastErr error
	for {
		var root struct {
			Version string `json:"version"`
		}
		if lastErr = c.do(ctx, http.MethodGet, "/", nil, &root); lastErr == nil && root.Version != "" {
			return root.Version, nil
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("qdrant did not become ready: %v", lastErr)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (c *Client) CreateCollection(ctx context.Context, name string, body map[string]any) error {
	return c.do(ctx, http.MethodPut, "/collections/"+url.PathEscape(name), body, nil)
}

func (c *Client) CreatePayloadIndex(ctx context.Context, collection, field, schema string) error {
	body := map[string]any{"field_name": field, "field_schema": schema}
	return c.do(ctx, http.MethodPut, "/collections/"+url.PathEscape(collection)+"/index?wait=true", body, nil)
}

type SparseVector struct {
	Indices []uint32  `json:"indices"`
	Values  []float32 `json:"values"`
}

type Point struct {
	ID      int64           `json:"id"`
	Vector  any             `json:"vector"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

func (c *Client) Upsert(ctx context.Context, collection string, points []Point) error {
	return c.do(ctx, http.MethodPut, "/collections/"+url.PathEscape(collection)+"/points?wait=true",
		map[string]any{"points": points}, nil)
}

type CollectionInfo struct {
	Status              string `json:"status"`
	OptimizerStatus     any    `json:"optimizer_status"`
	PointsCount         int64  `json:"points_count"`
	IndexedVectorsCount int64  `json:"indexed_vectors_count"`
}

func (c *Client) Collection(ctx context.Context, name string) (CollectionInfo, error) {
	var out struct {
		Result CollectionInfo `json:"result"`
	}
	err := c.do(ctx, http.MethodGet, "/collections/"+url.PathEscape(name), nil, &out)
	return out.Result, err
}

// Query runs a nearest-neighbour query via the Query API and returns point ids in rank order.
func (c *Client) Query(ctx context.Context, collection string, body map[string]any) ([]int64, error) {
	var out struct {
		Result struct {
			Points []struct {
				ID int64 `json:"id"`
			} `json:"points"`
		} `json:"result"`
	}
	if err := c.do(ctx, http.MethodPost, "/collections/"+url.PathEscape(collection)+"/points/query", body, &out); err != nil {
		return nil, err
	}
	ids := make([]int64, len(out.Result.Points))
	for i, p := range out.Result.Points {
		ids[i] = p.ID
	}
	return ids, nil
}
