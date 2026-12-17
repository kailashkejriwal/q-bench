"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { CapacityPanel, type CapacityState } from "@/components/CapacityPanel";
import { Stepper } from "@/components/Stepper";
import { ClusterTopologyStep } from "@/components/steps/ClusterTopologyStep";
import { DatasetStep } from "@/components/steps/DatasetStep";
import { DeploymentStep } from "@/components/steps/DeploymentStep";
import { FilteringStep } from "@/components/steps/FilteringStep";
import { IndexStep } from "@/components/steps/IndexStep";
import { QuantizationStep } from "@/components/steps/QuantizationStep";
import { QueryTypeStep } from "@/components/steps/QueryTypeStep";
import { ReviewStep } from "@/components/steps/ReviewStep";
import type { StepProps } from "@/components/steps/types";
import { ApiError, CAPACITY_ESTIMATION_ENABLED, estimateCapacity, fetchSchema, IS_MOCK, submitRun } from "@/lib/api";
import { NutanixButton, NutanixCallout, NutanixCard } from "@/components/ui/NutanixComponents";
import { buildPayload, configFingerprint, emptyDraft, reconcile, stepPath, validateConfig } from "@/lib/config";
import { availabilityError, useDatasetStatuses } from "@/lib/datasetStatus";
import type { ApiFieldError, BenchmarkSchema, DraftConfig, RunPayload, RunResponse, StepId } from "@/lib/types";

const DRAFT_KEY = "q-bench:draft";
const RUNS_KEY = "q-bench:runs";

/** Steps whose Continue button stays disabled until the step is valid. */
const GATED_STEPS: Partial<Record<StepId, string>> = {
  deployment: "Select a deployment mode to continue.",
  clusterTopology: "Enter valid shard and replica values to continue.",
};

interface PersistedDraft {
  schemaVersion: string;
  draft: DraftConfig;
  currentStep: StepId;
  visited: StepId[];
}

export interface SubmittedRun extends RunResponse {
  submittedAt: string;
  payload: RunPayload;
}

type SchemaState = { status: "loading" } | { status: "error"; message: string } | { status: "ready"; schema: BenchmarkSchema };

type SubmitState =
  | { status: "idle" }
  | { status: "pending" }
  | { status: "success"; run: SubmittedRun }
  | { status: "error"; message: string; fieldErrors: ApiFieldError[] };

export function Wizard() {
  const [schemaState, setSchemaState] = useState<SchemaState>({ status: "loading" });

  const loadSchema = useCallback(() => {
    setSchemaState({ status: "loading" });
    fetchSchema()
      .then((schema) => setSchemaState({ status: "ready", schema }))
      .catch((e: Error) => setSchemaState({ status: "error", message: e.message }));
  }, []);

  useEffect(loadSchema, [loadSchema]);

  return (
    <>
      {IS_MOCK && (
        <div className="container wizard-inner">
          <p className="mock-banner" role="note">
            <strong>Mock data mode.</strong> Schema, datasets, and run submission come from the built-in mock API. Set{" "}
            <code>NEXT_PUBLIC_BENCH_API_BASE</code> to use the benchmark service.
          </p>
        </div>
      )}
      {schemaState.status === "loading" && (
        <div className="container wizard-inner">
          <p className="status" role="status">
            <span className="spinner" aria-hidden="true" /> Loading benchmark configuration schema…
          </p>
        </div>
      )}
      {schemaState.status === "error" && (
        <div className="container wizard-inner">
          <NutanixCallout variant="error" role="alert">
            <p>
              <strong>Couldn&apos;t load the configuration schema.</strong> {schemaState.message} Benchmark options and
              defaults come from this schema, so configuration can&apos;t continue without it.
            </p>
            <NutanixButton variant="secondary" onClick={loadSchema}>
              Retry
            </NutanixButton>
          </NutanixCallout>
        </div>
      )}
      {schemaState.status === "ready" && <WizardForm schema={schemaState.schema} />}
    </>
  );
}

function WizardForm({ schema }: { schema: BenchmarkSchema }) {
  const [draft, setDraftState] = useState<DraftConfig>(emptyDraft);
  const draftRef = useRef(draft);
  const setDraft = useCallback((next: DraftConfig) => {
    draftRef.current = next;
    setDraftState(next);
  }, []);
  const [currentStep, setCurrentStep] = useState<StepId>("deployment");
  const [visited, setVisited] = useState<StepId[]>(["deployment"]);
  const [hydrated, setHydrated] = useState(false);
  const [resets, setResets] = useState<string[]>([]);
  const [showErrors, setShowErrors] = useState(false);
  const [submit, setSubmit] = useState<SubmitState>({ status: "idle" });
  const [capacity, setCapacity] = useState<CapacityState>({ status: "idle" });
  const pendingRef = useRef(false);
  const calcPendingRef = useRef(false);
  const headingRef = useRef<HTMLHeadingElement>(null);
  const focusHeading = useRef(false);

  const selectedDatasetId = draft.dataset?.id;
  const datasetStatus = useDatasetStatuses((id) => currentStep === "dataset" || id === selectedDatasetId);
  const datasetUnavailable = draft.dataset
    ? availabilityError(
        draft.dataset.name,
        datasetStatus.statuses[draft.dataset.id],
        datasetStatus.requestErrors[draft.dataset.id],
      )
    : null;
  const errors: ApiFieldError[] = [
    ...validateConfig(schema, draft),
    ...(datasetUnavailable ? [{ step: "dataset" as const, field: "datasetAvailability", message: datasetUnavailable }] : []),
  ];
  const steps = stepPath(draft.deploymentMode);
  const current = Math.max(0, steps.findIndex((s) => s.id === currentStep));
  const maxReached = Math.max(0, ...steps.map((s, i) => (visited.includes(s.id) ? i : 0)));
  const stepErrors = (i: number) => errors.filter((e) => e.step === steps[i].id);
  const firstInvalid = (() => {
    const i = steps.findIndex((_, idx) => stepErrors(idx).length > 0);
    return i === -1 ? steps.length : i;
  })();
  const currentKey = errors.length === 0 ? configFingerprint(schema, draft) : null;
  const capacityReady =
    !CAPACITY_ESTIMATION_ENABLED ||
    (capacity.status === "success" && capacity.key === currentKey && capacity.confirmed);

  useEffect(() => {
    try {
      const raw = localStorage.getItem(DRAFT_KEY);
      if (raw) {
        const saved = JSON.parse(raw) as PersistedDraft;
        if (saved.schemaVersion === schema.schemaVersion) {
          const base = emptyDraft();
          const { draft: restored, resets: restoreResets } = reconcile(schema, {
            ...base,
            ...saved.draft,
            topology: { ...base.topology, ...saved.draft.topology },
          });
          const path = stepPath(restored.deploymentMode);
          const restoredErrors = validateConfig(schema, restored);
          const invalidAt = path.findIndex((s) => restoredErrors.some((e) => e.step === s.id));
          const limit = invalidAt === -1 ? path.length - 1 : invalidAt;
          const savedIndex = path.findIndex((s) => s.id === saved.currentStep);
          setDraft(restored);
          setVisited(Array.isArray(saved.visited) ? saved.visited : ["deployment"]);
          setCurrentStep(path[Math.min(Math.max(savedIndex, 0), limit)].id);
          if (restoreResets.length) setResets(restoreResets);
        }
      }
    } catch {
      localStorage.removeItem(DRAFT_KEY);
    }
    setHydrated(true);
  }, [schema]);

  useEffect(() => {
    if (!hydrated) return;
    const data: PersistedDraft = { schemaVersion: schema.schemaVersion, draft, currentStep, visited };
    localStorage.setItem(DRAFT_KEY, JSON.stringify(data));
  }, [hydrated, schema.schemaVersion, draft, currentStep, visited]);

  // Re-check the selected dataset after reload, on selection, and before review; the service is the source of truth.
  const { refresh: refreshDataset } = datasetStatus;
  const onReview = currentStep === "review";
  useEffect(() => {
    if (hydrated && selectedDatasetId) refreshDataset(selectedDatasetId);
  }, [hydrated, selectedDatasetId, onReview, refreshDataset]);

  useEffect(() => {
    if (focusHeading.current) {
      headingRef.current?.focus();
      focusHeading.current = false;
    }
  }, [currentStep, submit.status]);

  const update = useCallback(
    (fn: (d: DraftConfig) => DraftConfig) => {
      if (pendingRef.current || calcPendingRef.current) return;
      const result = reconcile(schema, fn(draftRef.current));
      draftRef.current = result.draft;
      setDraft(result.draft);
      if (result.resets.length) setResets(result.resets);
      const nextKey = configFingerprint(schema, result.draft);
      setCapacity((c) =>
        "key" in c && c.key !== nextKey ? { status: "idle", invalidated: c.status === "success" } : c,
      );
      setSubmit((s) => (s.status === "error" ? { status: "idle" } : s));
    },
    [schema],
  );

  const goToStep = (id: StepId) => {
    if (id === currentStep) return;
    focusHeading.current = true;
    setShowErrors(false);
    setCurrentStep(id);
    setVisited((v) => (v.includes(id) ? v : [...v, id]));
  };
  const goTo = (index: number) => goToStep(steps[index].id);

  const onContinue = () => {
    if (stepErrors(current).length) {
      setShowErrors(true);
      return;
    }
    goTo(current + 1);
  };

  const onCalculate = async () => {
    if (calcPendingRef.current || pendingRef.current || !currentKey) return;
    const payload = buildPayload(schema, draft);
    const key = currentKey;
    calcPendingRef.current = true;
    setCapacity({ status: "pending", key });
    try {
      const estimate = await estimateCapacity(payload);
      setCapacity({ status: "success", key, payload, estimate, confirmed: false });
    } catch (e) {
      const err = e instanceof ApiError ? e : new ApiError((e as Error).message, 0);
      setCapacity({ status: "error", key, message: err.message, unavailable: err.status === 404 || err.status === 501 });
    } finally {
      calcPendingRef.current = false;
    }
  };

  const onRun = async () => {
    if (pendingRef.current || calcPendingRef.current) return;
    if (errors.length) {
      setShowErrors(true);
      return;
    }
    let payload: RunPayload;
    if (CAPACITY_ESTIMATION_ENABLED) {
      if (capacity.status !== "success" || capacity.key !== currentKey || !capacity.confirmed) return;
      payload = capacity.payload;
    } else {
      payload = buildPayload(schema, draft);
    }
    pendingRef.current = true;
    setSubmit({ status: "pending" });
    try {
      const res = await submitRun(payload);
      const run: SubmittedRun = { ...res, submittedAt: new Date().toISOString(), payload };
      const history = JSON.parse(localStorage.getItem(RUNS_KEY) ?? "[]") as SubmittedRun[];
      localStorage.setItem(RUNS_KEY, JSON.stringify([run, ...history].slice(0, 50)));
      focusHeading.current = true;
      setSubmit({ status: "success", run });
    } catch (e) {
      const err = e instanceof ApiError ? e : new ApiError((e as Error).message, 0);
      setSubmit({ status: "error", message: err.message, fieldErrors: err.fieldErrors });
    } finally {
      pendingRef.current = false;
    }
  };

  const startOver = () => {
    setDraft(emptyDraft());
    setResets([]);
    setVisited(["deployment"]);
    setSubmit({ status: "idle" });
    setCapacity({ status: "idle" });
    goToStep("deployment");
  };

  if (!hydrated) return null;

  if (submit.status === "success") {
    const { run } = submit;
    return (
      <div className="container wizard-inner">
        <NutanixCard role="region" aria-labelledby="success-heading">
        <h2 id="success-heading" ref={headingRef} tabIndex={-1}>
          Benchmark run submitted
        </h2>
        <dl className="details">
          <dt>Run ID</dt>
          <dd>
            <code>{run.runId}</code>
          </dd>
          <dt>Status</dt>
          <dd>{run.status}</dd>
          <dt>Submitted</dt>
          <dd>{new Date(run.submittedAt).toLocaleString()}</dd>
        </dl>
        <details className="advanced">
          <summary>Submitted configuration (schema v{run.payload.schemaVersion})</summary>
          <pre className="code-block">{JSON.stringify(run.payload, null, 2)}</pre>
        </details>
        <div className="actions">
          <a href="/runs" className="nui-button nui-button--primary button primary">View runs &amp; progress</a>
          <NutanixButton variant="secondary" onClick={() => setSubmit({ status: "idle" })}>
            Edit and run again
          </NutanixButton>
          <NutanixButton variant="ghost" onClick={startOver}>
            Configure a new run
          </NutanixButton>
        </div>
        </NutanixCard>
      </div>
    );
  }

  const completed = steps.map((_, i) => i < firstInvalid && i < maxReached);
  const reachable = steps.map((_, i) => i <= Math.min(maxReached, firstInvalid));
  const pending = submit.status === "pending";
  const isLast = current === steps.length - 1;
  const stepProps: StepProps = { schema, draft, update, errors: stepErrors(current), showErrors };
  const step = steps[current];
  const calcPending = capacity.status === "pending";
  const gateMessage =
    step.id === "dataset" && datasetUnavailable
      ? "Continue is available once the selected dataset is downloaded and verified."
      : stepErrors(current).length > 0
      ? GATED_STEPS[step.id]
      : isLast && errors.length === 0 && !capacityReady
        ? "Calculate capacity and confirm the target machine has these resources to enable Run."
        : undefined;

  return (
    <>
      <Stepper steps={steps} current={current} completed={completed} reachable={reachable} onSelect={goTo} />

      {resets.length > 0 && (
        <div className="container wizard-inner">
          <NutanixCallout variant="info" role="status" aria-live="polite">
            <div>
              <p>
                <strong>Some later selections were reset because they no longer fit your choices:</strong>
              </p>
              <ul>
                {resets.map((r) => (
                  <li key={r}>{r}</li>
                ))}
              </ul>
            </div>
            <button type="button" className="link-button" onClick={() => setResets([])}>
              Dismiss
            </button>
          </NutanixCallout>
        </div>
      )}

      <div className="container wizard-inner">
        <NutanixCard aria-labelledby="step-heading">
        <h2 id="step-heading" ref={headingRef} tabIndex={-1}>
          <span className="step-kicker">
            Step {current + 1} of {steps.length}
          </span>
          {step.title}
        </h2>

        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (isLast) onRun();
            else onContinue();
          }}
          noValidate
        >
          <fieldset disabled={pending || calcPending} className="plain">
            {step.id === "deployment" && <DeploymentStep {...stepProps} />}
            {step.id === "clusterTopology" && <ClusterTopologyStep {...stepProps} />}
            {step.id === "queryType" && <QueryTypeStep {...stepProps} />}
            {step.id === "filtering" && <FilteringStep {...stepProps} />}
            {step.id === "dataset" && <DatasetStep {...stepProps} datasetStatus={datasetStatus} />}
            {step.id === "quantization" && <QuantizationStep {...stepProps} />}
            {step.id === "index" && <IndexStep {...stepProps} />}
            {step.id === "review" && (
              <ReviewStep {...stepProps} allErrors={errors} onGoToStep={goToStep} />
            )}
          </fieldset>

          {step.id === "review" && CAPACITY_ESTIMATION_ENABLED && (
            <CapacityPanel
              state={capacity.status !== "idle" && capacity.key !== currentKey ? { status: "idle" } : capacity}
              configReady={currentKey !== null}
              disabled={pending}
              onCalculate={onCalculate}
              onConfirmChange={(confirmed) =>
                setCapacity((c) => (c.status === "success" ? { ...c, confirmed } : c))
              }
            />
          )}

          {submit.status === "error" && (
            <NutanixCallout variant="error" role="alert">
              <p>
                <strong>The run couldn&apos;t be started.</strong> {submit.message}
              </p>
              {submit.fieldErrors.length > 0 && (
                <ul>
                  {submit.fieldErrors.map((e, i) => {
                    const idx = steps.findIndex((s) => s.id === e.step);
                    return (
                      <li key={i}>
                        {idx >= 0 ? (
                          <button type="button" className="link-button" onClick={() => goTo(idx)}>
                            Step {idx + 1} · {steps[idx].title}
                          </button>
                        ) : (
                          e.step
                        )}
                        {" — "}
                        <code>{e.field}</code>: {e.message}
                      </li>
                    );
                  })}
                </ul>
              )}
              <p className="help">Your configuration is preserved. Adjust it or try again.</p>
            </NutanixCallout>
          )}

          {gateMessage && (
            <p id="continue-hint" className="help gate-hint">
              {gateMessage}
            </p>
          )}

          <div className="actions">
            <NutanixButton variant="ghost" onClick={startOver} disabled={pending || calcPending}>
              Start over
            </NutanixButton>
            <span className="spacer" />
            {current > 0 && (
              <NutanixButton variant="secondary" onClick={() => goTo(current - 1)} disabled={pending}>
                Back
              </NutanixButton>
            )}
            <NutanixButton
              variant="primary"
              type="submit"
              disabled={pending || (isLast && (calcPending || errors.length > 0)) || !!gateMessage}
              aria-disabled={pending}
              aria-describedby={gateMessage ? "continue-hint" : undefined}
            >
              {isLast ? (
                pending ? (
                  <>
                    <span className="spinner" aria-hidden="true" /> Starting run…
                  </>
                ) : submit.status === "error" ? (
                  "Retry run"
                ) : (
                  "Run benchmark"
                )
              ) : (
                "Continue"
              )}
            </NutanixButton>
          </div>
        </form>
        </NutanixCard>
      </div>
    </>
  );
}
