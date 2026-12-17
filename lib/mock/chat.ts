import { buildPayload, emptyDraft, validateConfig } from "@/lib/config";
import { mockDatasets, mockSchema } from "@/lib/mock/data";
import { mockLocalStatus, withMockLocal } from "@/lib/mock/downloads";
import { createMockRun } from "@/lib/mock/runs";
import type { ChatActivity, ChatProposal, ChatTurn, Dataset, FilterMode } from "@/lib/types";

/**
 * Scripted stand-in for the NAI-backed assistant, used when the UI runs without a backend.
 * It reads the mock catalog and builds payloads the same way the manual stepper does, but its
 * "understanding" is keyword matching: it exists to exercise the UI contract, not to plan.
 */

export const MOCK_MODELS = [
  { id: "mock-assistant", displayName: "Mock assistant (scripted)" },
];

interface Criteria {
  filterMode?: FilterMode;
  target?: number;
  technique?: string | null;
  smallest?: boolean;
}

interface Session {
  criteria: Criteria;
  proposal: ChatProposal | null;
  run: { proposalId: string; runId: string } | null;
}

const store = globalThis as unknown as { __qbenchMockChat?: Map<string, Session> };
const sessions = () => (store.__qbenchMockChat ??= new Map());

const BANNER = "_Mock assistant: scripted replies from the UI mock catalog, no NAI model involved._\n\n";

function parseCount(text: string): number | undefined {
  const m = text.match(/(\d+(?:\.\d+)?)\s*(k|m|thousand|million)?\s*vectors?/i) ?? text.match(/\b(\d+(?:\.\d+)?)(k|m)\b/i);
  if (!m) return undefined;
  const unit = (m[2] ?? "").toLowerCase();
  const mult = unit.startsWith("k") || unit === "thousand" ? 1_000 : unit.startsWith("m") ? 1_000_000 : 1;
  return Math.round(parseFloat(m[1]) * mult);
}

function updateCriteria(c: Criteria, text: string) {
  const t = text.toLowerCase();
  if (/\bunfiltered\b|no filter|without filter/.test(t)) c.filterMode = "unfiltered";
  else if (/filter/.test(t)) c.filterMode = "filtered";
  if (/no quantization|without quantization|unquantized/.test(t)) c.technique = null;
  else for (const tech of mockSchema.quantization.techniques) if (t.includes(tech.id.replace("_", " ")) || t.includes(tech.id)) c.technique = tech.id;
  if (/smallest|small dataset|tiny/.test(t)) c.smallest = true;
  c.target = parseCount(text) ?? c.target;
}

function candidates(c: Criteria): Dataset[] {
  return mockDatasets
    .filter((d) => d.supportedQueryTypes.includes("dense"))
    .filter((d) => c.filterMode !== "filtered" || d.supportsFiltering)
    .filter((d) => !c.technique || d.supportedQuantization.includes(c.technique))
    .filter((d) => !c.target || (d.vectorCount >= c.target / 2 && d.vectorCount <= c.target * 2))
    .sort((a, b) => a.vectorCount - b.vectorCount || (a.downloadSizeBytes ?? 0) - (b.downloadSizeBytes ?? 0));
}

function propose(session: Session, d: Dataset, c: Criteria): ChatProposal {
  const dataset = withMockLocal(d);
  const draft = emptyDraft();
  draft.deploymentMode = "standalone";
  draft.queryType = "dense";
  draft.filterMode = c.filterMode ?? "unfiltered";
  draft.dataset = dataset;
  draft.quantization.technique = c.technique ?? null;
  if (draft.filterMode === "filtered") {
    const field = dataset.payloadFields.find((f) => f.filterable);
    if (field) draft.index.payloadFields = [field.name];
  }
  const payload = buildPayload(mockSchema, draft);
  const blockers = validateConfig(mockSchema, draft);
  const proposal: ChatProposal = {
    id: `prop_mock_${crypto.randomUUID().slice(0, 8)}`,
    payload,
    dataset,
    ready: blockers.length === 0 && dataset.local?.status === "ready",
    blockers,
  };
  session.proposal = proposal;
  return proposal;
}

export function mockChatTurn(sessionId: string | undefined, text: string): ChatTurn {
  let id = sessionId;
  if (!id || !sessions().has(id)) {
    id = `chat_mock_${crypto.randomUUID().replace(/-/g, "")}`;
    sessions().set(id, { criteria: {}, proposal: null, run: null });
  }
  const session = sessions().get(id)!;
  updateCriteria(session.criteria, text);
  const c = session.criteria;
  const found = candidates(c);
  const activities: ChatActivity[] = [{ tool: "list_datasets", label: `Searched the mock dataset catalog (${found.length} ${found.length === 1 ? "match" : "matches"})`, status: "ok" }];

  if (found.length === 0) {
    session.proposal = null;
    return {
      sessionId: id,
      activities,
      content: `${BANNER}No mock dataset matches all of that. Try a different vector count, or drop the quantization or filtering requirement.`,
    };
  }
  const pick = found[0];
  const proposal = propose(session, pick, c);
  activities.push({ tool: "propose_run", label: "Validated the configuration", status: proposal.blockers?.length ? "error" : "ok" });
  const assumed = c.filterMode ? "" : " I assumed **unfiltered** search; say \"filtered\" to change that.";
  return {
    sessionId: id,
    activities,
    proposal,
    content:
      `${BANNER}The ${c.smallest || !c.target ? "smallest" : "closest"} matching dataset is **${pick.name}** ` +
      `(${pick.vectorCount.toLocaleString("en-US")} vectors).${assumed} Review the configuration below and confirm when ready.`,
  };
}

export type MockConfirm =
  | { ok: true; runId: string; created: boolean }
  | { ok: false; status: number; code: string; message: string };

export function mockConfirm(sessionId: string, proposalId: string): MockConfirm {
  const session = sessions().get(sessionId);
  if (!session) return { ok: false, status: 404, code: "session_not_found", message: "This conversation is no longer available. Start a new conversation." };
  if (session.run?.proposalId === proposalId) return { ok: true, runId: session.run.runId, created: false };
  if (!session.proposal) return { ok: false, status: 409, code: "no_proposal", message: "There is no proposed configuration to confirm." };
  if (session.proposal.id !== proposalId) return { ok: false, status: 409, code: "proposal_stale", message: "The configuration changed since you reviewed it." };
  const d = mockDatasets.find((x) => x.id === session.proposal!.payload.datasetId)!;
  if (mockLocalStatus(d).status !== "ready") return { ok: false, status: 422, code: "invalid_config", message: `Dataset "${d.name}" is not downloaded yet.` };
  const { payload } = session.proposal;
  const runId = `run_mock_${crypto.randomUUID().slice(0, 8)}`;
  createMockRun(runId, "queued", { datasetId: payload.datasetId, queryType: payload.queryType, filterMode: payload.filterMode });
  session.run = { proposalId, runId };
  return { ok: true, runId, created: true };
}

export function mockDiscard(sessionId: string): boolean {
  const session = sessions().get(sessionId);
  if (!session) return false;
  session.proposal = null;
  return true;
}
