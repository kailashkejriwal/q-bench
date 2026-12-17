---
name: q-bench-engineer
description: Guides AI coding agents implementing or reviewing Q-Bench in its Next.js UI and Go backend, including benchmark configuration, datasets, NAI chatbot, run execution, metrics, and Excel export. Use for any code change in the Q-Bench repository.
---
# Q-Bench Engineering

Implement small, correct changes that follow the repository's actual code and API contracts. Treat the checked-in code, backend schema, dataset catalog, and current PRDs as the source of truth; do not assume a feature described for a future version is already implemented.

## Before changing code

1. Inspect repository instructions (`AGENTS.md` and relevant nested instructions), the relevant PRD, and the files directly involved. For Go, inspect `go.mod`, handlers, types, services, and tests. For Next.js, inspect `package.json`, API clients, components, and tests.
2. Trace the data flow from UI request through Go validation to the run executor and report. Reuse existing types and endpoints where possible.
3. State a short plan and any unresolved dependency before editing. Keep the diff limited to the requested feature.
4. Use targeted `rg`, file reads, and existing test commands. Do not write or run throwaway Python scripts for simple repository inspection. Do not download datasets or run long/network-heavy commands unless required and authorized; explain the purpose first.

## Product and architecture invariants

* Keep the Next.js UI in `q-bench/` and Go backend code in `q-bench/backend/`.
* V1 executes locally on the backend VM. Keep execution behind the existing executor boundary so remote workers can be added later; do not add SSH or remote execution unless explicitly requested.
* Treat runtime capability/schema responses as authoritative. Do not expose or submit query/deployment modes the backend does not support. Current implementation may be narrower than the roadmap; inspect it before coding.
* Keep capacity estimation disabled unless the user explicitly asks to restore it. Continue collecting actual CPU, RAM, and disk metrics during benchmark runs.
* Dataset names, vector counts, supported query types, filters, payload field types, quantization, source URLs, and checksums must come from the catalog or verified files. Never invent them. Keep small datasets eligible when registered; do not impose an undocumented minimum size.
* Reuse verified local dataset files. A catalog-cache TTL must never delete dataset files or cause a repeat download. Reflect real download state and progress; cancellation must not mark partial data ready.
* For scenario-based chatbot requests, map intent to curated, versioned backend recipes. Have the model propose structured configuration only; validate every field in Go and require explicit user confirmation before creating a run.
* NAI credentials are secrets. Never place a NuToken in prompts, model context, logs, reports, or browser storage. Use it only for gateway authorization, over TLS, following the existing session/secret design.
* Generate Excel workbooks in the browser. The Go backend may return authorized JSON report data but must not generate or store XLSX files unless the user changes this requirement.
* Do not grant the chatbot shell, Python, arbitrary HTTP, or direct Qdrant-control tools. Use narrowly allowlisted backend operations.

## Implementation workflow

1. Convert the request into explicit acceptance criteria and identify affected layers: UI, API/schema, dataset catalog, executor, reporting, or NAI conversation logic.
2. Use backend-provided defaults, enums, ranges, and validation. Required fields without defaults must be requested; invalid inputs must return a useful error and valid choices. Do not silently coerce unknown values.
3. Keep direct parameter entry and scenario-based configuration converging on the same validated run configuration and existing run API.
4. Make asynchronous runs idempotent. Preserve run IDs, status events, and the existing progress stream. Do not start or duplicate a run before explicit confirmation.
5. For UI changes, include loading, empty, error, and retry states where relevant; keep interactions accessible and responsive.
6. Add focused tests at the layer where behavior is enforced. Cover invalid and boundary inputs, not just the happy path.
7. Run the repository's existing relevant tests, lint, and type checks. Discover commands from project files; do not guess them. Report changed files, checks run, and any failures or assumptions.

## Correctness and efficiency

* Do not add dependencies unless existing libraries cannot meet the requirement; explain the choice.
* Do not create repeated exploratory scripts or rerun successful commands without a reason. Prefer one targeted inspection and one focused validation pass.
* Do not silently swallow errors or fall back to fake/default benchmark data. Missing datasets, unsupported capabilities, unavailable estimates, and absent ground truth must be explicit.
* For metrics and reports, preserve units, run configuration, dataset version, and provenance. Mark unavailable metrics as unavailable rather than fabricating values.
* Before finishing, inspect the diff for unrelated changes, leaked secrets, stale config values, and UI/backend contract mismatches.

 