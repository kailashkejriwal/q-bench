# Q-Bench backend (MVP)

Go service behind the Q-Bench stepper UI. It serves the benchmark schema and an approved dataset catalog,
downloads and verifies datasets once, runs Qdrant in Docker per benchmark run, drives the workload from a
built-in load generator, streams progress over SSE, and stores a final report.

Standard library only; no external Go dependencies.

## Run it

Prerequisites: Go 1.26+, Docker (engine or Docker Desktop) reachable via the `docker` CLI.

```sh
cd backend
go run ./cmd/qbench-server          # listens on :8080, data in ./data
```

Point the UI at it (from the repo root):

```sh
NEXT_PUBLIC_BENCH_API_BASE=http://localhost:8080/api/v1 npm run dev
```

Then download a dataset before running a benchmark (the UI has no download control yet):

```sh
curl -X POST localhost:8080/api/v1/datasets/dbpedia-openai-100k-1536-angular/download
curl localhost:8080/api/v1/datasets/dbpedia-openai-100k-1536-angular   # watch .local.status
```

Tests: `go test -race ./...` (no Docker or network needed — Docker and Qdrant are faked at their boundaries).

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `QBENCH_ADDR` | `:8080` (VM prod `127.0.0.1:8080` loopback only behind `:3000` proxy) | Listen address — use loopback when behind proxy, never `0.0.0.0:8080` exposed |
| `QBENCH_PUBLIC_ORIGIN` | unset (VM discovers `https://<VM>:3000`) | Single public origin for browser/CORS; auto-merged into `QBENCH_CORS_ORIGINS`, validated `https://host:3000`, never `*` with cookies |
| `QBENCH_DATA_DIR` | `./data` (VM `/var/lib/qbench` → `~/qbench-data` outside clone, persistent) | Persistent datasets, manifest, runs, reports |
| `QBENCH_CATALOG` | `config/catalog.json` | Approved dataset manifest |
| `QBENCH_SCHEMA` | `config/schema.json` | Schema served to the UI |
| `QBENCH_CATALOG_REFRESH` | `30s` | Max frequency of catalog re-stat (re-parsed only when changed) |
| `QBENCH_ALLOWED_DOWNLOAD_HOSTS` | `storage.googleapis.com` | Catalog URLs must use one of these hosts |
| `QBENCH_CORS_ORIGINS` | `http://localhost:3000` (VM `https://<VM>:3000` via `QBENCH_PUBLIC_ORIGIN`) | Comma-separated UI origins (`*` allows any but never with credentialed cookies) |
| `QBENCH_ALLOW_LOOPBACK_ORIGINS` | `true` | When true, allow loopback origins `http/https://localhost:*`, `http/https://127.0.0.1:*`, `http/https://[::1]:*` for local port forwarding (e.g., `ssh -L 3000:localhost:3000` → `https://127.0.0.1:3000`). Strict parsed exact host (no substring), any forwarded port. Canonical `QBENCH_PUBLIC_ORIGIN` unchanged; external origins still rejected. Set `false` for strict prod-only. |
| `QBENCH_DOCKER_BIN` | `docker` | Docker CLI |
| `QBENCH_QDRANT_IMAGE` | `qdrant/qdrant:v1.13.4` | Must match `qdrantVersion` in the schema (a mismatch is reported as a warning) |
| `QBENCH_QDRANT_CPUS` / `QBENCH_QDRANT_MEMORY` | unset | Optional `docker run --cpus/--memory` limits |
| `QBENCH_MAX_CONCURRENT_RUNS` | `1` | Runs beyond this wait in `queued` |
| `QBENCH_SEARCH_PARALLEL` | `8` | Concurrent query workers |
| `QBENCH_MAX_QUERIES` | `0` (all) | Cap on measured test queries |
| `QBENCH_WARMUP_QUERIES` | `100` | Unmeasured queries before benchmarking |
| `QBENCH_UPLOAD_BATCH_SIZE` / `QBENCH_UPLOAD_PARALLEL` | `256` / `4` | Ingestion batching |
| `QBENCH_SAMPLE_INTERVAL` | `2s` | Resource sampling interval |
| `QBENCH_INDEXING_TIMEOUT` | `2h` | Max wait for the collection to become green |
| `QBENCH_KEEP_CONTAINER` | `false` | Leave the Qdrant container running after a run (debugging) |
| `QBENCH_LLM_ENABLED` | `true` (deprecated, ignored) | Live chat is always enabled; flag is deprecated and ignored |
| `QBENCH_LLM_API_BASE` | `https://tokens.corp.nutanix.com/enterpriseai/gateway/v1` | NAI Gateway base URL (must be `https://…`, routed via Go only) |
| `QBENCH_LLM_MODEL` | `muse-spark-816b` | Default model ID; only used if returned for the user and on the reviewed list |
| `QBENCH_LLM_MAX_TOKENS` | `4096` | `max_tokens` per NAI request |
| `QBENCH_LLM_TIMEOUT` | `90s` | Per-request timeout to NAI (context limits, rate limits map to user codes) |
| `QBENCH_LLM_MAX_TOOL_ROUNDS` | `6` | Bounded tool-call loop before returning a tool-loop error |
| `QBENCH_LLM_COMPATIBLE_MODELS` | `muse-spark-816b` | Comma-separated reviewed IDs verified for tool calling; gateway `/models` does not advertise tool support |

## VM deployment (`https://<VM>:3000` single origin)

See `../docs/VM_DEPLOYMENT.md` for the one-command production flow (`./start.vm.sh` on approved Nutanix Linux VM builds `next build` + Go behind TLS proxy on `:3000` to loopback `127.0.0.1:3001`/`127.0.0.1:8080` with relative `/api/v1`, SSE `proxy_buffering off`), lifecycle (`start.vm.sh` foreground streaming backend logs only + `status.vm.sh`/`stop.vm.sh`), network/TLS/SSO prerequisites, and second-machine verification. Local dev stays `./start.local.sh` (`next dev`, `localhost:3000` direct).

## Chat assistant (NAI)

*Entry:* the landing page is chat-first (`app/page.tsx:9`). `Configure manually` keeps the existing stepper.
Live mode is always on: `./start.sh` (local) or `./start.vm.sh` (VM) start with live NAI; per-user NuToken still required. `GET /api/v1/chat/status` always returns `mode: live` (the `disabled` mode is retained only for backward compat).

**Models:** on first NuToken entry the UI calls `GET /api/v1/chat/models` (`lib/api.ts:128`) which proxies the gateway `GET /models` with `Authorization: Bearer <NuToken>`. The backend filters to the reviewed `QBENCH_LLM_COMPATIBLE_MODELS` list and returns only those plus `unverified` count. The default is offered only when present for that user.

**Auth:** NuToken is entered in a `type="password"` field (`ChatPanel.tsx:309`), kept in component memory only, sent only as `X-NuToken` to Go, then as `Authorization: Bearer` to NAI (`backend/internal/llm/llm.go:247`). It never touches `localStorage`, prompts, tool args/results, logs, or committed files; errors redact `Bearer …` (`llm.go:391`).

**Flow:** user goal → `POST /api/v1/chat` with `{message, model, sessionId}` → Go `Manager.Send` calls `POST /chat/completions` with nested `type: function` tools (`chat/tools.go:67`), decodes `content:null` / `finish_reason:"tool_calls"` / numeric|null `stop_reason` (`llm.go:139`), dispatches only `get_capabilities`/`list_datasets`/`get_dataset`/`propose_run` against the real catalog, appends `assistant {tool_calls}` + `tool {tool_call_id, content}` and re-calls NAI (bounded rounds). Criteria (`goal`, `targetVectorCount`, `quantization`, `preference: smallest`) are retained in `Session.criteria` and `list_datasets` ranks by vector count then size (`chat/tools.go:364`). Validation via `propose_run` uses schema/catalog defaults; `Confirm` (`POST /api/v1/chat/{id}/confirm`) creates exactly one run idempotently and `ChatRunStatus` polls `/runs/{id}`.

**Troubleshooting:** `401/403` → re-enter NuToken; `400 tools_unsupported` → choose another verified model; `context_limit` → start new conversation; `429` → wait and retry. Mock mode (`NEXT_PUBLIC_BENCH_API_BASE` unset) shows a “Mock mode” badge and never calls NAI.

## API (`/api/v1`)

Routes and payloads follow `lib/api.ts` and `lib/types.ts`. Errors are `{message, fieldErrors?: [{step, field, message}]}`
with the UI's step ids, so validation messages land on the right step.

| Method & path | Notes |
|---|---|
| `GET /schema` | Served from `config/schema.json`. Deployment modes, query types and filter modes may carry `available: false` + `unavailableReason`; the UI shows them disabled with that reason and validation rejects them with it |
| `GET /datasets?queryType=&filtering=` | `{datasets: [...]}`; each dataset adds `version`, `downloadSizeBytes`, `groundTruth`, `local` (`ready` / `not_downloaded` / `downloading` + `phase` and bytes / `failed` + `error`) |
| `GET /datasets/{id}` | Single dataset with local state |
| `POST /datasets/{id}/download` | 202 while downloading, 200 if already ready; idempotent |
| `POST /capacity-estimates` | **501** `{code: "estimator_unavailable"}` — see open decisions |
| `POST /runs` | 201 `{runId, status: "queued"}`; 422 with field errors; 409 `{runId}` if an identical config is queued/running |
| `GET /runs` | Run list, newest first |
| `GET /runs/{id}` | Status, progress, latest metrics; includes the report once finished |
| `GET /runs/{id}/events` | SSE (see below) |
| `GET /runs/{id}/report` | 404 until the run finishes |
| `POST /runs/{id}/cancel` | 202; 409 if already finished |
| `GET /chat/status` | `200 {enabled: true, mode: live}` (always live; `disabled` retained for backward compat) |
| `GET /chat/models` | `200 {models: ChatModel[], defaultModel, unverified}` via NAI `GET /models`; 401 missing/invalid NuToken, 502 gateway error; supports `?refresh=1` |
| `POST /chat` | `200 {sessionId, content, activities, proposal, runId}`; 400 token in message/too long, 401/403 NAI auth, 429 rate-limit, 504 NAI timeout; preserves session/criteria |
| `POST /chat/{id}/confirm` | `201 {runId, status, created:true}` or `200 {runId, created:false}` duplicate; 409 stale proposal, 422 invalid config |

Run states: `queued → preparing → starting_qdrant → ingesting → warming_up → benchmarking → scoring → completed`,
or `failed` / `cancelled` from any state.

**Events.** Every event has a per-run sequence number (`id:` in SSE) and an `event:` type: `state`, `progress`
(`{stage: upload|indexing|warmup|queries, done, total}`), `metrics` (one resource sample), `warning`, and a final
`complete`. Events are appended to disk before they are broadcast. A client that reconnects with `Last-Event-ID`
(sent automatically by `EventSource`) or `?since=<seq>` gets every later event replayed, then live ones. For a
finished run the stream replays and closes.

## Datasets

`config/catalog.json` lists only datasets whose archives were downloaded and checked against this code: MD5 from
the bucket's `x-goog-hash`, then vector shape, payload presence, test-query count, and ground-truth depth and
filtering measured by `datasets.Inspect`.

| id | vectors | ground truth |
|---|---|---|
| `dbpedia-openai-100k-1536-angular` | 100,000 × 1536, Cosine | top-10, unfiltered |
| `random-match-int-1m-100-angular-filters` | 1,000,000 × 100 | top-25, integer match filters |
| `random-match-keyword-1m-100-angular-filters` | 1,000,000 × 100 | top-25, keyword match filters |
| `random-range-float-1m-100-angular-filters` | 1,000,000 × 100 | top-25, float range filters |
| `h-and-m-2048-angular-filters` | 105,100 × 2048 | top-25, keyword match filters |

Other archives the UI mock referenced (`glove-100-angular`, `arxiv`, geo, etc.) are not at the published bucket
paths and are not included. To add a dataset, append an entry with `id`, `version`, `source.url`, `sizeBytes`, and
`checksum` (`md5:<base64>` or `sha256:<hex>`). The catalog is re-read without a restart.

**Storage** (`$QBENCH_DATA_DIR/datasets`): `manifest.json` keyed by `id@version`; data in `<id>/<version>/`.
Downloads go to `.tmp/<id@version>.part` (resumed with HTTP Range), are verified, extracted to `.tmp/…extract`,
inspected, then renamed into place. Only then is the entry marked `ready`. A failed checksum deletes the partial file;
an interrupted download stays resumable. On startup, a `ready` entry whose files are missing becomes `failed`. Catalog
refreshes never delete data. If the catalog checksum for a version changes, that version is reported `failed`
until it is downloaded again.

## Runs and reports

`$QBENCH_DATA_DIR/runs/<runId>/`: `spec.json` (the immutable, versioned `RunSpec`: raw UI payload, server-resolved
effective config, dataset id/version/checksum), `state.json`, `events.jsonl`, `report.json`.

On startup, runs left non-terminal by a crash are marked `failed`, and every container labelled `qbench.managed=true`
is removed. On SIGINT/SIGTERM, active runs are cancelled and their containers removed before exit.

**Execution (`executor.Local`).** Each run gets a fresh container (`qbench-<runId>`) with Qdrant storage on an
anonymous Docker volume, so it is deleted with the container and avoids bind-mount I/O overhead on Docker Desktop.
The port is published on 127.0.0.1 only. The executor creates the collection (HNSW, quantization, vector size and
distance from the catalog), creates the selected payload indexes, uploads with point id = row index, and waits for
`green` with no pending optimizations. It then warms up and runs the test queries through the Query API with
`hnsw_ef`, `exact`, and quantization `rescore` and `oversampling` (only when quantization is on). For filtered runs it
translates each query's conditions (`and`→`must`, `or`→`should`, `match`, `range`, `geo`→`geo_radius`).

**Report.** Contents:
- Ingest: upload and indexing time.
- Benchmark: QPS, mean/p50/p95/p99/max latency, errors.
- Accuracy and resources (below), plus the full sample time series.
- Warnings, errors, environment notes, and the exact config.

Accuracy:
- Recall@k and NDCG@k (binary relevance) are computed against the dataset's exact neighbours.
- Each query is scored against its own ground truth; filtered queries can have fewer than k true neighbours.
- Queries whose filter matches nothing are counted in `skippedQueries`.
- Accuracy is reported as unavailable, with a reason, when filtered ground truth would score an unfiltered run
  (or the reverse), or when `top_k` exceeds the ground-truth depth.

Resource sources are kept separate, and a source that cannot be measured is listed under `unavailable` rather than
reported as zero:
- Qdrant container: `docker stats` CPU, memory and block I/O, plus storage size measured inside the container.
- Host CPU/RAM and block-device I/O: Linux `/proc` only.
- Data-dir filesystem usage: statfs.
- Load generator (this process): CPU and max RSS.

**Swapping the executor.** `executor.RunExecutor` takes a `RunSpec` and an `EventSink`. A remote implementation can
receive the same JSON spec and relay the same sink calls; nothing in `runs` or `api` depends on Docker.

## Open decisions and known limits

1. **Capacity estimates (blocks the UI Run button).** No estimator ships, because a defensible CPU/RAM/disk
   formula needs inputs the UI does not collect: payload sizes, on-disk vs in-RAM placement, and a QPS/concurrency
   target. The endpoint returns 501 and the UI correctly shows "unavailable", but its gate then keeps **Run
   disabled against this backend**. Decide either to supply an estimator (`api.CapacityEstimator`) or to relax the
   gate when the service reports `estimator_unavailable`.
2. **Cluster mode is disabled.** The UI collects shards and replicas but not node count. A single-host multi-node
   cluster would also need labelling as non-representative. The served schema lists Cluster as unavailable, and
   validation rejects `cluster` with that reason as a step-level message.
3. **Dense only.** Sparse and hybrid need datasets and executor support; the schema lists them as unavailable.
4. **Colocated load generation.** The load generator shares the host with Qdrant, and every report says so.
   Set `QBENCH_QDRANT_CPUS` and `QBENCH_QDRANT_MEMORY` to isolate Qdrant.
5. **Qdrant version.** It is pinned by image tag, and the schema must declare the same version.
6. **The UI has no dataset download or run-progress views yet.** The API supports both: `local` status with a
   download endpoint, and SSE.
