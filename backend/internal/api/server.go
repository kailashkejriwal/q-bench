// Package api exposes the HTTP contract consumed by the Next.js UI (lib/api.ts).
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"strconv"
	"time"

	"qbench/internal/auth"
	"qbench/internal/catalog"
	"qbench/internal/chat"
	"qbench/internal/contract"
	"qbench/internal/datasets"
	"qbench/internal/llm"
	"qbench/internal/runs"
)

// CapacityEstimator is the extension point for BE-13. No estimator ships in v1, because a defensible
// CPU/RAM/disk formula needs inputs the UI does not collect yet (payload sizes, storage placement,
// target QPS/concurrency). TODO: implement once the estimation contract is agreed.
type CapacityEstimator interface {
	Estimate(ctx context.Context, p contract.RunPayload) (any, error)
}

type HostInfoProvider interface {
	Get() contract.HostInfo
}

type Server struct {
	Schema               contract.Schema
	Catalog              catalog.Catalog
	Datasets             datasets.Store
	Runs                 *runs.Manager
	Capacity             CapacityEstimator // nil: unavailable
	HostInfo             HostInfoProvider
	CORSOrigins          []string
	AllowLoopbackOrigins bool
	Heartbeat            time.Duration

	// Chat is the NAI-backed assistant; always enabled (QBENCH_LLM_ENABLED is deprecated).
	Chat *chat.Manager

	// Auth stores NuTokens server-side, keyed by opaque session IDs in HttpOnly cookies.
	Auth *auth.Store
	// SessionCookieName overrides auth.DefaultCookieName when set.
	SessionCookieName   string
	SessionCookieSecure *bool // nil means default secure (true); false allows localhost HTTP
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, map[string]string{"status": "ok"}) })
	mux.HandleFunc("GET /api/v1/schema", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, s.Schema) })
	mux.HandleFunc("GET /api/v1/datasets", s.listDatasets)
	mux.HandleFunc("GET /api/v1/datasets/{id}", s.getDataset)
	mux.HandleFunc("POST /api/v1/datasets/{id}/download", s.downloadDataset)
	mux.HandleFunc("POST /api/v1/datasets/{id}/cancel", s.cancelDownload)
	mux.HandleFunc("POST /api/v1/capacity-estimates", s.capacity)
	mux.HandleFunc("GET /api/v1/host-info", s.hostInfo)
	mux.HandleFunc("GET /api/v1/runs", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, s.Runs.List()) })
	mux.HandleFunc("POST /api/v1/runs", s.createRun)
	mux.HandleFunc("GET /api/v1/runs/{id}", s.getRun)
	mux.HandleFunc("GET /api/v1/runs/{id}/report", s.getReport)
	mux.HandleFunc("GET /api/v1/runs/{id}/events", s.events)
	mux.HandleFunc("POST /api/v1/runs/{id}/cancel", s.cancelRun)
	mux.HandleFunc("GET /api/v1/chat/status", s.chatStatus)
	mux.HandleFunc("POST /api/v1/auth/session", s.authCreate)
	mux.HandleFunc("GET /api/v1/auth/session", s.authStatus)
	mux.HandleFunc("DELETE /api/v1/auth/session", s.authDestroy)
	mux.HandleFunc("GET /api/v1/chat/models", s.chatModels)
	mux.HandleFunc("POST /api/v1/chat/model", s.chatCheckModel)
	mux.HandleFunc("POST /api/v1/chat", s.chat)
	mux.HandleFunc("POST /api/v1/chat/{id}/confirm", s.chatConfirm)
	return s.cors(mux)
}

func (s *Server) sessionCookieName() string {
	if s.SessionCookieName != "" {
		return s.SessionCookieName
	}
	if s.Auth != nil {
		return auth.DefaultCookieName
	}
	return auth.DefaultCookieName
}

func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Ensure every request has a correlation ID for NAI exchange tracing
		ctx, corrID := ensureCorrID(r.Context())
		r = r.WithContext(ctx)
		origin := r.Header.Get("Origin")
		allowed := s.isOriginAllowed(origin)
		if allowed {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Last-Event-ID, X-NuToken")
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		}
		// Handle preflight immediately; mirror CORS headers on OPTIONS.
		if r.Method == http.MethodOptions {
			// Validate Origin on state-changing preflights when credentials are used.
			if r.Header.Get("Origin") != "" && !allowed {
				log.Printf("[NAI corr=%s] INCOMING method=OPTIONS route=%s cors_forbidden Origin=%q headers: %s", corrID, r.URL.Path, llm.Redact(origin, ""), llm.RedactHeadersString(r.Header, ""))
				writeCoded(w, http.StatusForbidden, "cors_forbidden", "Origin not allowed.", nil)
				logUIResponse(corrID, http.StatusForbidden, "cors_forbidden", "Origin not allowed.")
				log.Printf("[NAI corr=%s] OUTBOUND Origin: (not sent - CORS preflight blocked before NAI)", corrID)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// listDatasets filters like the UI mock: ?queryType=dense&filtering=filtered|unfiltered (filterMode is accepted too).
func (s *Server) listDatasets(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	queryType := q.Get("queryType")
	filtering := q.Get("filtering")
	if filtering == "" {
		filtering = q.Get("filterMode")
	}
	all, _ := s.Catalog.List()
	out := []contract.Dataset{}
	for _, d := range all {
		if queryType != "" && !slices.Contains(d.SupportedQueryTypes, queryType) {
			continue
		}
		if filtering == "filtered" && !d.SupportsFiltering {
			continue
		}
		out = append(out, d.View(s.Datasets.Status(d)))
	}
	writeJSON(w, 200, map[string]any{"datasets": out})
}

func (s *Server) getDataset(w http.ResponseWriter, r *http.Request) {
	d, ok := s.Catalog.Get(r.PathValue("id"))
	if !ok {
		writeError(w, 404, "Dataset not found in the approved catalog.", nil)
		return
	}
	writeJSON(w, 200, d.View(s.Datasets.Status(d)))
}

func (s *Server) downloadDataset(w http.ResponseWriter, r *http.Request) {
	d, ok := s.Catalog.Get(r.PathValue("id"))
	if !ok {
		writeError(w, 404, "Dataset not found in the approved catalog.", nil)
		return
	}
	st := s.Datasets.StartDownload(d)
	code := http.StatusAccepted
	if st.Status == contract.LocalReady {
		code = http.StatusOK
	}
	writeJSON(w, code, d.View(st))
}

// cancelDownload stops an in-flight download: 202 with the dataset (phase "cancelling" until the transfer stops),
// or 409 with the current dataset when nothing is downloading. Verified data is never removed.
func (s *Server) cancelDownload(w http.ResponseWriter, r *http.Request) {
	d, ok := s.Catalog.Get(r.PathValue("id"))
	if !ok {
		writeError(w, 404, "Dataset not found in the approved catalog.", nil)
		return
	}
	st, cancelled := s.Datasets.Cancel(d)
	if !cancelled {
		writeJSON(w, http.StatusConflict, map[string]any{
			"message": "No download is in progress for this dataset.",
			"dataset": d.View(st),
		})
		return
	}
	writeJSON(w, http.StatusAccepted, d.View(st))
}

func (s *Server) capacity(w http.ResponseWriter, r *http.Request) {
	if s.Capacity == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{
			"code":    "estimator_unavailable",
			"message": "Capacity estimation is not available on this backend yet. No CPU, RAM, or disk estimate can be provided.",
		})
		return
	}
	var p contract.RunPayload
	if err := decode(r, &p); err != nil {
		writeError(w, 400, err.Error(), nil)
		return
	}
	est, err := s.Capacity.Estimate(r.Context(), p)
	if err != nil {
		writeError(w, 500, err.Error(), nil)
		return
	}
	writeJSON(w, 200, est)
}

func (s *Server) hostInfo(w http.ResponseWriter, _ *http.Request) {
	if s.HostInfo == nil {
		writeJSON(w, 200, contract.HostInfo{})
		return
	}
	writeJSON(w, 200, s.HostInfo.Get())
}

func (s *Server) createRun(w http.ResponseWriter, r *http.Request) {
	var p contract.RunPayload
	if err := decode(r, &p); err != nil {
		writeError(w, 400, err.Error(), nil)
		return
	}
	view, err := s.Runs.Create(p)
	var verr *runs.ValidationError
	var dup *runs.DuplicateError
	switch {
	case errors.As(err, &verr):
		writeError(w, http.StatusUnprocessableEntity, "The configuration is invalid. Fix the highlighted fields and try again.", verr.Fields)
	case errors.As(err, &dup):
		writeJSON(w, http.StatusConflict, map[string]string{"message": "An identical run is already queued or running.", "runId": dup.RunID})
	case err != nil:
		writeError(w, 500, err.Error(), nil)
	default:
		writeJSON(w, http.StatusCreated, map[string]any{"runId": view.RunID, "status": view.Status})
	}
}

func (s *Server) getRun(w http.ResponseWriter, r *http.Request) {
	v, err := s.Runs.Get(r.PathValue("id"))
	if err != nil {
		writeRunError(w, err)
		return
	}
	writeJSON(w, 200, v)
}

func (s *Server) getReport(w http.ResponseWriter, r *http.Request) {
	rep, err := s.Runs.Report(r.PathValue("id"))
	if err != nil {
		writeRunError(w, err)
		return
	}
	writeJSON(w, 200, rep)
}

func (s *Server) cancelRun(w http.ResponseWriter, r *http.Request) {
	if err := s.Runs.Cancel(r.PathValue("id")); err != nil {
		writeRunError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "cancelling"})
}

// events streams run events as SSE. Clients resume with the Last-Event-ID header (sent automatically
// by EventSource) or ?since=<seq>; all events after that sequence are replayed before live events.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	var after int64
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		after, _ = strconv.ParseInt(v, 10, 64)
	} else if v := r.URL.Query().Get("since"); v != "" {
		after, _ = strconv.ParseInt(v, 10, 64)
	}
	replay, live, unsubscribe, err := s.Runs.Subscribe(r.PathValue("id"), after)
	if err != nil {
		writeRunError(w, err)
		return
	}
	defer unsubscribe()
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, 500, "streaming unsupported", nil)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(200)
	fmt.Fprint(w, "retry: 3000\n\n")

	send := func(ev contract.Event) error {
		raw, _ := json.Marshal(ev)
		_, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.Seq, ev.Type, raw)
		return err
	}
	for _, ev := range replay {
		if send(ev) != nil {
			return
		}
	}
	flusher.Flush()
	if live == nil {
		return
	}
	hb := s.Heartbeat
	if hb == 0 {
		hb = 15 * time.Second
	}
	ticker := time.NewTicker(hb)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-live:
			if !ok {
				return
			}
			if send(ev) != nil {
				return
			}
			flusher.Flush()
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func writeRunError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, runs.ErrNotFound):
		writeError(w, 404, "Run not found.", nil)
	case errors.Is(err, runs.ErrNotActive):
		writeError(w, 409, "The run has already finished.", nil)
	case errors.Is(err, runs.ErrNoReport):
		writeError(w, 404, "The report is not available yet; it is written when the run finishes.", nil)
	default:
		log.Printf("api: %v", err)
		writeError(w, 500, err.Error(), nil)
	}
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

func writeError(w http.ResponseWriter, code int, msg string, fields []contract.FieldError) {
	body := map[string]any{"message": msg}
	if len(fields) > 0 {
		body["fieldErrors"] = fields
	}
	writeJSON(w, code, body)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// Correlation and full NAI diagnostics helpers (terminal-only, never disk)

// ensureCorrID returns a context with a correlation ID linking incoming Q-Bench request through NAI exchange.
func ensureCorrID(ctx context.Context) (context.Context, string) {
	if id := llm.CorrelationIDFromContext(ctx); id != "" {
		return ctx, id
	}
	id := llm.NewCorrelationID()
	return llm.ContextWithCorrelationID(ctx, id), id
}

// logIncoming logs the incoming Q-Bench request with correlation ID, method/route, headers and body redacted.
func logIncoming(corrID string, r *http.Request, body []byte, token string) {
	headers := llm.RedactHeadersString(r.Header, token)
	bodyStr := "(no body)"
	if len(body) > 0 {
		bodyStr = llm.RedactBodyString(body, token)
	} else if r.ContentLength > 0 || r.Header.Get("Content-Type") != "" {
		// Try to read body if not already provided (for logging only, preserve)
		bodyStr = "(body not captured)"
	}
	// Also note query params if any
	path := r.URL.Path
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}
	log.Printf("[NAI corr=%s] INCOMING method=%s route=%s\n  headers: %s\n  body: %s", corrID, r.Method, path, headers, bodyStr)
}

// logUIResponse logs the sanitized response/error returned to the UI.
func logUIResponse(corrID string, status int, code, msg string) {
	log.Printf("[NAI corr=%s] UI RESPONSE status=%d code=%s message=%q", corrID, status, code, msg)
}

// readBodyForLogging reads r.Body for logging, redacts, and restores it for downstream decode.
// It returns the raw bytes and a redacted string for logging. The token is used to redact secrets.
func readBodyForLogging(r *http.Request, token string, maxBytes int64) ([]byte, string) {
	if r.Body == nil {
		return nil, "(no body)"
	}
	// Limit read to maxBytes to avoid OOM, but spec says log full body — we use the same limit as decode (1MB) or custom
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if err != nil {
		log.Printf("warning: could not read request body for logging: %v", err)
		return nil, "(read error)"
	}
	// Restore body for downstream
	r.Body = io.NopCloser(bytes.NewReader(body))
	redacted := llm.RedactBodyString(body, token)
	return body, redacted
}
