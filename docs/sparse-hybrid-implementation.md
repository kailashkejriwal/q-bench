# Sparse and Hybrid Implementation Decision

**Date:** 2026-12-17
**Status:** Approved V1 — preserve pinned Qdrant, use versioned sparse vectors

## Gate decision

Per PRD open implementation gate, we evaluated two paths for sparse/hybrid:

1. **Server-side BM25 Document query vectorization** — requires Qdrant v1.15.3+ (per [Qdrant docs](https://qdrant.tech/documentation/search/hybrid-queries/)), which would force an image+client upgrade and re-validation of the pinned v1.13.4 baseline.
2. **Versioned sparse-vector artifacts** — keep Qdrant at v1.13.4 and ship matched sparse document/query vectors.

**Decision: Option 2 for V1.** Preserve `qdrantVersion: 1.13.4` in `backend/config/schema.json:3` and deliver sparse/hybrid via verified dataset artifacts containing pre-computed sparse indices/values. Record encoder, model, version, tokenizer, vocabulary, and IDF behavior in the dataset manifest (`sparseProfile` / `vectors[].sparse` in `backend/config/catalog.json`). Do not infer encoder, tokenizer, vocabulary, IDF, or fusion defaults from model names.

Rationale: avoids coupling a Qdrant upgrade to the first sparse release, keeps dense semantics unchanged, and lets hybrid use the existing `prefetch + fusion` API available since v1.10.0 (verified on v1.13.4). A future server-side BM25 path can be introduced as a separate, explicit migration with updated `sparseProfile.idf: server_bm25` and a schema version bump.

## What is recorded where

- **Dataset manifest / catalog:** `catalog.json` entries for `arxiv-bm25-300k-filters`, `msmarco-splade-500k`, `msmarco-hybrid-384-500k`, `wiki-hybrid-768-1m-filters` each carry `vectors[].sparse` and top-level `sparseProfile`/`hybridProfile` (encoder, model, version, tokenizer, vocabulary, IDF, fusion, prefetchLimit).
- **Run schema:** `schema.json` advertises `sparse` and `hybrid` query types, `sparse_on_disk`, `prefetch_limit`, and `fusion` (RRF baseline) with `appliesTo` gating; quantization remains `dense`/`hybrid` only. Fusion defaults to `rrf`; do not copy workload-specific oversampling/prefetch values as universal defaults.
- **Runtime contract:** `contract.DatasetVector.Sparse` and `contract.CatalogDataset.{SparseProfile,HybridProfile}` plus `DatasetRef.{SparseProfile,HybridProfile}` flow into `RunSpec`/`Report` for reproducibility. `ResolvedConfig` preserves `index.sparse_on_disk` and `query.{prefetch_limit,fusion}` even though Qdrant 1.13 has no dedicated sparse on-disk API field—the effective config is the source of truth.
- **Implementation notes:** IDF is applied exactly once per manifest (`dataset_idf` for BM25, `none` for SPLADE) and not re-applied at query time. Hybrid builds named `vectors` + `sparse_vectors` collections and issues `prefetch` (dense+sparse) + `fusion: rrf` query bodies (`bench.QueryBodyForMode`).

## Capability gating

- `schema.queryTypes` now lists `sparse` and `hybrid` as available; the Go executor (`executor/local.go`) still rejects mismatched vector kinds (sparse requires single sparse vector, hybrid requires one dense + one sparse) and fails preflight instead of silently downgrading to dense.
- `validate.Run` enforces paired dense/sparse IDs for hybrid and validates fusion/prefetch via schema enums/ranges.
- Rollout remains behind capability gating: a mode is only runnable when both the pinned Qdrant version and a verified dataset with matching vectors exist.

## Future upgrade path

If server-side BM25 is adopted: explicitly bump the Qdrant image to ≥1.15.3, add `idf: server_bm25` profile, test the new `Document` query path against the pinned client, and version the `RunSpec` if the wire format changes.
