"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import ReactMarkdown from "react-markdown";
import {
  ApiError,
  confirmChatProposal,
  createAuthSession,
  deleteAuthSession,
  discardChatProposal,
  fetchAuthSession,
  fetchChatModels,
  fetchChatStatus,
  fetchRun,
  sendChatMessage,
} from "@/lib/api";
import { useDatasetStatuses } from "@/lib/datasetStatus";
import type { ChatActivity, ChatModel, ChatProposal, ChatStatus, RunView } from "@/lib/types";
import { ActivityList } from "@/components/ActivityList";
import { ChatRunStatus, ProposalCard } from "@/components/ChatProposal";
import { NutanixBadge, NutanixButton, NutanixCallout, NutanixCard } from "@/components/ui/NutanixComponents";

/** Client-side ceiling for one turn; the backend bounds each upstream call separately. */
export const CHAT_TURN_TIMEOUT_MS = 150_000;

const EXAMPLES = [
  "Benchmark 100k vectors; dense; unfiltered; no quantization; recommend the smallest dataset",
  "Test filtered search on a dataset with keyword fields",
  "Compare scalar quantization on a small dataset",
];

/** Assistant Markdown: raw HTML is dropped, images are not loaded, and unsafe URLs are stripped by react-markdown. */
export function AssistantMarkdown({ content }: { content: string }) {
  return (
    <ReactMarkdown
      skipHtml
      disallowedElements={["img"]}
      components={{
        a: ({ children, href }) => (
          <a href={href} target="_blank" rel="noopener noreferrer">
            {children}
          </a>
        ),
      }}
    >
      {content}
    </ReactMarkdown>
  );
}

interface Message {
  id: number;
  role: "user" | "assistant" | "notice";
  content: string;
  activities?: ChatActivity[];
  proposal?: ChatProposal;
  proposalMeta?: {
    confirming: boolean;
    confirmError: string | null;
    run: { runId: string; created: boolean } | null;
  };
}

type ModelsState =
  | { kind: "idle" }
  | { kind: "loading" }
  | { kind: "error"; message: string; auth: boolean }
  | { kind: "ready"; models: ChatModel[]; unverified: number; diagnostics?: import("@/lib/types").ChatModelsDiagnostics };

interface Pending {
  text: string;
  controller: AbortController;
}

interface FailedTurn {
  text: string;
  message: string;
}

const errorMessage = (e: unknown) => (e instanceof Error ? e.message : "Something went wrong.");

export function ChatPanel({ onConfigureManually: _onConfigureManually }: { onConfigureManually?: () => void }) {
  const [status, setStatus] = useState<ChatStatus | null>(null);
  const [statusError, setStatusError] = useState<string | null>(null);

  // The NuToken is sent once as {token} to POST /api/v1/auth/session and the server stores it
  // in process memory behind an opaque HttpOnly cookie. We keep the draft only until connect.
  const [tokenDraft, setTokenDraft] = useState("");
  const [authenticated, setAuthenticated] = useState(false);
  const [authChecked, setAuthChecked] = useState(false);
  const [expiresAt, setExpiresAt] = useState<string | null>(null);
  const [connecting, setConnecting] = useState(false);
  const [connectError, setConnectError] = useState<string | null>(null);
  const [models, setModels] = useState<ModelsState>({ kind: "idle" });
  const [model, setModel] = useState("");

  const [messages, setMessages] = useState<Message[]>([]);
  const [input, setInput] = useState("");
  const [sessionId, setSessionId] = useState<string | undefined>();
  const [pending, setPending] = useState<Pending | null>(null);
  const [failed, setFailed] = useState<FailedTurn | null>(null);

  const [proposal, setProposal] = useState<ChatProposal | null>(null);
  const [confirming, setConfirming] = useState(false);
  const [confirmError, setConfirmError] = useState<string | null>(null);
  const [run, setRun] = useState<{ runId: string; created: boolean } | null>(null);
  const [runView, setRunView] = useState<RunView | null>(null);
  const [sessionMenuOpen, setSessionMenuOpen] = useState(false);
  const [proposalDrawerOpen, setProposalDrawerOpen] = useState(true);
  const [isNarrow, setIsNarrow] = useState(false);

  const nextId = useRef(1);
  const timedOut = useRef(false);
  const bottomRef = useRef<HTMLDivElement>(null);
  const composerRef = useRef<HTMLTextAreaElement>(null);
  const datasets = useDatasetStatuses((id) => id === proposal?.dataset.id);

  const loadStatus = useCallback(() => {
    setStatusError(null);
    fetchChatStatus()
      .then(setStatus)
      .catch((e) => setStatusError(errorMessage(e)));
  }, []);
  useEffect(loadStatus, [loadStatus]);

  useEffect(() => {
    bottomRef.current?.scrollIntoView?.({ behavior: "smooth", block: "nearest" });
  }, [messages, pending, proposal, run]);

  const { ingest } = datasets;
  useEffect(() => {
    if (proposal) ingest([proposal.dataset]);
  }, [proposal, ingest]);

  useEffect(() => {
    if (!sessionMenuOpen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setSessionMenuOpen(false);
    };
    const onClick = (e: MouseEvent) => {
      const target = e.target as HTMLElement;
      if (!target.closest(".chat-session-menu")) setSessionMenuOpen(false);
    };
    document.addEventListener("keydown", onKey);
    document.addEventListener("click", onClick);
    return () => {
      document.removeEventListener("keydown", onKey);
      document.removeEventListener("click", onClick);
    };
  }, [sessionMenuOpen]);

  useEffect(() => {
    if (typeof window.matchMedia !== "function") return;
    const mql = window.matchMedia("(max-width: 1100px)");
    const handler = () => setIsNarrow(mql.matches);
    handler();
    if (typeof mql.addEventListener === "function") {
      mql.addEventListener("change", handler);
      return () => mql.removeEventListener("change", handler);
    } else {
      // Safari <14 fallback
      // @ts-ignore
      mql.addListener(handler);
      // @ts-ignore
      return () => mql.removeListener(handler);
    }
  }, []);

  useEffect(() => {
    if (proposal) setProposalDrawerOpen(true);
  }, [proposal?.id]);

  // Single source of truth for run status keyed by runId; polls in place and updates one card.
  useEffect(() => {
    if (!run) {
      setRunView(null);
      return;
    }
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout>;
    const terminal = new Set(["completed", "failed", "cancelled"]);
    const poll = async () => {
      try {
        const r = await fetchRun(run.runId);
        if (cancelled) return;
        setRunView(r);
        if (terminal.has(r.status)) return;
      } catch {
        // Keep previous view; retry
      }
      if (!cancelled) timer = setTimeout(poll, 2000);
    };
    void poll();
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [run?.runId]);

  const addMessage = (role: Message["role"], content: string, activities?: ChatActivity[]) =>
    setMessages((m) => [...m, { id: nextId.current++, role, content, activities }]);

  const loadModels = useCallback(async (refresh = false) => {
    setModels({ kind: "loading" });
    try {
      const res = await fetchChatModels(undefined, refresh);
      setModels({ kind: "ready", models: res.models, unverified: res.unverified ?? 0, diagnostics: res.diagnostics });
      setModel((current) => {
        if (current && res.models.some((m) => m.id === current)) return current;
        if (res.defaultModel && res.models.some((m) => m.id === res.defaultModel)) return res.defaultModel;
        return "";
      });
    } catch (e) {
      const auth = e instanceof ApiError && (e.status === 401 || e.status === 403);
      if (auth && (e as ApiError).code === "token_expired") {
        setAuthenticated(false);
        setExpiresAt(null);
        setModels({ kind: "idle" });
        setModel("");
      }
      setModels({ kind: "error", message: errorMessage(e), auth });
    }
  }, []);

  // On mount, silently restore authenticated state via HttpOnly cookie.
  useEffect(() => {
    if (!status?.enabled) return;
    let cancelled = false;
    fetchAuthSession()
      .then((s) => {
        if (cancelled) return;
        setAuthChecked(true);
        if (s.authenticated) {
          setAuthenticated(true);
          setExpiresAt(s.expiresAt ?? null);
          void loadModels(false);
        } else {
          setAuthenticated(false);
        }
      })
      .catch(() => {
        if (!cancelled) setAuthChecked(true);
      });
    return () => {
      cancelled = true;
    };
  }, [status?.enabled, loadModels]);

  const connect = async () => {
    const tok = tokenDraft.trim();
    if (!tok) return;
    setConnecting(true);
    setConnectError(null);
    try {
      const res = await createAuthSession(tok);
      // Clear token from browser state immediately on success per spec (never stored client-side).
      setTokenDraft("");
      setAuthenticated(true);
      setExpiresAt(res.expiresAt ?? null);
      setAuthChecked(true);
      await loadModels(false);
    } catch (e) {
      const msg = errorMessage(e);
      setConnectError(msg);
      if (e instanceof ApiError && (e.code === "nai_auth" || e.status === 401)) {
        setModels({ kind: "error", message: msg, auth: true });
      }
    } finally {
      setConnecting(false);
    }
  };

  const forgetToken = async () => {
    pending?.controller.abort();
    setSessionMenuOpen(false);
    try {
      await deleteAuthSession();
    } catch {
      // Best effort; clear local state even if network fails
    }
    setAuthenticated(false);
    setExpiresAt(null);
    setAuthChecked(true);
    setModels({ kind: "idle" });
    setModel("");
    setConnectError(null);
    setSessionId(undefined);
    setProposal(null);
    if (messages.length > 0) addMessage("notice", "Session ended. Enter your NuToken again to start a new conversation.");
  };

  const send = async (text: string) => {
    const message = text.trim();
    if (!message || pending || !authenticated || !model) return;
    const controller = new AbortController();
    timedOut.current = false;
    const timer = setTimeout(() => {
      timedOut.current = true;
      controller.abort();
    }, CHAT_TURN_TIMEOUT_MS);
    setFailed(null);
    setInput("");
    addMessage("user", message);
    setPending({ text: message, controller });
    try {
      const turn = await sendChatMessage({ message, model, sessionId }, undefined, controller.signal);
      setSessionId(turn.sessionId);
      addMessage("assistant", turn.content, turn.activities);
      if (turn.proposal && turn.proposal.id !== proposal?.id) {
        setProposal(turn.proposal);
        setConfirmError(null);
        setRun(null);
      } else if (!turn.proposal) {
        setProposal(null);
      }
    } catch (e) {
      setMessages((m) => m.slice(0, -1));
      setInput((current) => current || message);
      if (controller.signal.aborted) {
        setFailed({
          text: message,
          message: timedOut.current
            ? "The assistant took too long to respond, so the request was stopped. Try again or choose another model."
            : "Request cancelled. Your message is back in the composer.",
        });
        return;
      }
      setFailed({ text: message, message: errorMessage(e) });
      if (e instanceof ApiError) {
        if (e.code === "model_unavailable") void loadModels(true);
        if (e.code === "nai_auth" || e.code === "token_expired") {
          setAuthenticated(false);
          setModels({ kind: "error", message: e.message, auth: true });
        }
        if (e.code === "session_not_found" || e.code === "session_forbidden") setSessionId(undefined);
      }
    } finally {
      clearTimeout(timer);
      setPending(null);
    }
  };

  const confirm = async () => {
    if (!proposal || !sessionId || confirming) return;
    setConfirming(true);
    setConfirmError(null);
    try {
      const res = await confirmChatProposal(sessionId, proposal.id, undefined);
      setRun({ runId: res.runId, created: res.created });
    } catch (e) {
      const fields = e instanceof ApiError ? e.fieldErrors.map((f) => f.message) : [];
      setConfirmError([errorMessage(e), ...fields].join(" "));
    } finally {
      setConfirming(false);
    }
  };

  const requestChange = () => {
    composerRef.current?.focus();
  };

  const edit = async () => {
    if (!sessionId) return;
    try {
      await discardChatProposal(sessionId, undefined);
      setProposal(null);
      addMessage("notice", "Proposal dismissed. Tell the assistant what to change.");
    } catch (e) {
      setConfirmError(errorMessage(e));
    }
  };

  const newConversation = () => {
    pending?.controller.abort();
    setMessages([]);
    setSessionId(undefined);
    setProposal(null);
    setRun(null);
    setFailed(null);
    setConfirmError(null);
  };

  // ---- render ----

  if (!status) {
    return (
      <div className="chat-container">
        {statusError ? (
          <NutanixCallout variant="error">
            Couldn&apos;t reach the benchmark service: {statusError}{" "}
            <NutanixButton variant="secondary" size="sm" onClick={loadStatus}>
              Retry
            </NutanixButton>
          </NutanixCallout>
        ) : (
          <p className="help" role="status">
            <span className="spinner" aria-hidden="true" /> Checking whether the assistant is available…
          </p>
        )}
      </div>
    );
  }

  if (!status.enabled) {
    const manualButton = _onConfigureManually ? (
      <NutanixButton variant="secondary" size="sm" onClick={_onConfigureManually}>
        Configure manually
      </NutanixButton>
    ) : null;
    return (
      <div className="chat-container">
        <NutanixCard>
          <h2>Q-Bench assistant is off</h2>
          <p>{status.message ?? "Live chat is disabled on this backend."}</p>
          {manualButton ? <div className="actions">{manualButton}</div> : <p className="help">Use the Configure Manually tab in the top navigation to continue.</p>}
        </NutanixCard>
      </div>
    );
  }

  const isMock = status.mode === "mock";
  const hasProposal = proposal !== null;
  const isSplit = hasProposal;

  if (!authenticated) {
    return (
      <div className="chat-container chat-container--auth">
        <div className="auth-panel">
          {isMock && (
            <p className="help auth-mock-badge" role="status">
              <NutanixBadge variant="warning">Mock mode</NutanixBadge>
            </p>
          )}
          <NutanixCard className="auth-card">
            <div className="auth-header">
              <h2 className="auth-heading">Connect to NAI</h2>
              <p className="auth-description">Describe the benchmark you want and the assistant will propose a validated configuration for you to review.</p>
            </div>
            <form
              className="auth-form"
              onSubmit={(e) => {
                e.preventDefault();
                void connect();
              }}
            >
              <div className="auth-field">
                <label htmlFor="nutoken" className="auth-label">
                  NuToken
                </label>
                <input
                  id="nutoken"
                  type="password"
                  className="text-input auth-input"
                  autoComplete="off"
                  placeholder="Enter your NuToken"
                  value={tokenDraft}
                  onChange={(e) => setTokenDraft(e.target.value)}
                  disabled={connecting}
                  aria-describedby="nutoken-help"
                />
              </div>
              <div id="nutoken-help" className="auth-security-note" role="note">
                <span className="auth-security-icon" aria-hidden="true">
                  <svg width="16" height="16" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                    <path d="M8 1.5L2.5 4v4.2c0 3.1 2.1 5.3 5.5 6.3 3.4-1 5.5-3.2 5.5-6.3V4L8 1.5z" stroke="currentColor" strokeWidth="1.2" fill="none" />
                    <path d="M6.2 8.2l1.4 1.4 2.6-3" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" fill="none" />
                  </svg>
                </span>
                <p className="help auth-security-text">
                  Your NuToken is sent once to the Q-Bench backend over HTTPS, validated against NAI, and stored only in server memory for this browser
                  session (HttpOnly session cookie, 30 min idle / 8 h absolute). It is never written to disk or local storage. Reloading the page keeps you signed in until expiry.
                </p>
              </div>
              {connecting && (
                <p className="help auth-loading" role="status">
                  <span className="spinner" aria-hidden="true" /> Validating NuToken…
                </p>
              )}
              {connectError && (
                <NutanixCallout variant="error" role="alert" className="auth-error">
                  {connectError}
                </NutanixCallout>
              )}
              {models.kind === "error" && models.auth && <p className="help chat-error-text auth-model-error">{models.message}</p>}
              <div className="auth-actions">
                <NutanixButton variant="primary" type="submit" disabled={!tokenDraft.trim() || connecting} className="auth-submit">
                  {connecting ? (
                    <>
                      <span className="spinner" aria-hidden="true" /> Connecting…
                    </>
                  ) : (
                    "Connect"
                  )}
                </NutanixButton>
              </div>
            </form>
          </NutanixCard>
          {!authChecked && (
            <p className="help auth-restore" role="status">
              <span className="spinner" aria-hidden="true" /> Restoring session…
            </p>
          )}
        </div>
      </div>
    );
  }

  const modelBar = (
    <div className="chat-toolbar" role="toolbar" aria-label="Model and session">
      {isMock && (
        <NutanixBadge variant="warning" title="Scripted replies from the UI mock; no NAI model is called.">
          Mock mode
        </NutanixBadge>
      )}
      <div className="model-selector" style={{ flex: 1, minWidth: 0 }}>
        {models.kind === "loading" && (
          <span className="help" role="status">
            Loading models…
          </span>
        )}
        {models.kind === "error" && (
          <>
            <span className="help chat-error-text">{models.message}</span>
            {models.auth ? (
              <NutanixButton variant="secondary" size="sm" onClick={forgetToken}>
                Enter a new NuToken
              </NutanixButton>
            ) : (
              <NutanixButton variant="secondary" size="sm" onClick={() => loadModels(true)}>
                Retry
              </NutanixButton>
            )}
          </>
        )}
        {models.kind === "ready" && models.models.length === 0 && (
          <>
            <span className="help">
              No models available for your NuToken. The gateway returned no chat models.
              {models.diagnostics ? ` (received ${models.diagnostics.rawCount}, offered ${models.diagnostics.offeredCount}, filtered ${models.diagnostics.filteredNonChat} non-chat, ${models.diagnostics.filteredDuplicate} duplicates)` : ""}
            </span>
            <NutanixButton variant="ghost" size="sm" onClick={() => loadModels(true)}>
              Refresh
            </NutanixButton>
          </>
        )}
        {models.kind === "ready" && models.models.length > 0 && (
          <>
            <label htmlFor="model-select" className="help" style={{ whiteSpace: "nowrap" }}>
              Model
            </label>
            <select id="model-select" value={model} onChange={(e) => setModel(e.target.value)} disabled={!!pending}>
              {!model && <option value="">Choose a model…</option>}
              {models.models.map((m) => (
                <option key={m.id} value={m.id}>
                  {m.displayName ? `${m.displayName} (${m.id})` : m.id}
                  {m.toolSupport === "unverified" ? " - unverified for Q-Bench tools" : m.toolSupport === "unsupported" ? " - tools not supported" : ""}
                </option>
              ))}
            </select>
            <NutanixButton variant="ghost" size="sm" onClick={() => loadModels(true)} disabled={!!pending}>
              Refresh
            </NutanixButton>
          </>
        )}
      </div>
      <div className="chat-session-menu">
        <NutanixButton
          variant="ghost"
          size="sm"
          aria-label="Session options"
          aria-expanded={sessionMenuOpen}
          aria-haspopup="menu"
          onClick={() => setSessionMenuOpen((o) => !o)}
        >
          ⋯
        </NutanixButton>
        {sessionMenuOpen && (
          <div role="menu" className="chat-session-menu-dropdown" onClick={() => setSessionMenuOpen(false)}>
            <button
              role="menuitem"
              type="button"
              className="chat-session-menu-item"
              onClick={() => void forgetToken()}
            >
              Forget token and disconnect
            </button>
          </div>
        )}
      </div>
      {expiresAt && <span className="help" title={`Session expires ${expiresAt}`}>Session active</span>}
      {models.kind === "ready" && models.models.length > 0 && models.diagnostics && (
        <details className="model-diagnostics">
          <summary>Model diagnostics</summary>
          <div>
            Showing {models.diagnostics.offeredCount} of {models.diagnostics.rawCount} received ({models.diagnostics.filteredNonChat} filtered non-chat, {models.diagnostics.filteredDuplicate} duplicates, {models.diagnostics.unverifiedToolCount} unverified for tools, source: {models.diagnostics.source})
            {models.unverified > 0 ? `; ${models.unverified} unverified for tool calls` : ""}
          </div>
          {models.unverified > 0 && <div>Some models are unverified for Q-Bench tool actions; they remain selectable for general chat but may not complete run proposals.</div>}
        </details>
      )}
    </div>
  );

  const canSend = !!input.trim() && !pending && !!model && models.kind === "ready";

  const workspaceClass = isSplit ? "chat-workspace chat-workspace--split" : "chat-workspace chat-workspace--centered";

  return (
    <div className={workspaceClass}>
      <div className="chat-main">
        <div className="chat-container">
          {modelBar}
          <div className={`chat-messages${messages.length > 0 || pending ? " has-messages" : ""}`} aria-live="polite">
        {messages.length === 0 && !pending && !proposal ? (
          <div className="chat-welcome">
            <p>What would you like to benchmark? For example:</p>
            <div className="chat-examples">
              {EXAMPLES.map((ex) => (
                <NutanixButton key={ex} variant="secondary" size="sm" onClick={() => setInput(ex)}>
                  {ex}
                </NutanixButton>
              ))}
            </div>
          </div>
        ) : (
          messages.map((m) =>
            m.role === "notice" ? (
              <p key={m.id} className="help chat-notice">
                {m.content}
              </p>
            ) : (
              <div key={m.id} className={`chat-message chat-${m.role}`}>
                <NutanixBadge variant={m.role === "user" ? "info" : "default"}>{m.role === "user" ? "You" : "Assistant"}</NutanixBadge>
                {m.activities && m.activities.length > 0 && <ActivityList activities={m.activities} />}
                <div className="chat-message-content">
                  {m.role === "user" ? (
                    <p className="chat-user-text">{m.content}</p>
                  ) : (
                    <div className="markdown">
                      <AssistantMarkdown content={m.content} />
                    </div>
                  )}
                </div>
              </div>
            ),
          )
        )}
        {pending && (
          <div className="chat-message chat-assistant" role="status">
            <NutanixBadge variant="default">Assistant</NutanixBadge>
            <div className="chat-message-content">
              <span className="spinner" aria-hidden="true" /> Thinking… (the assistant may look up the catalog before answering)
              <NutanixButton variant="ghost" size="sm" onClick={() => pending.controller.abort()}>
                Cancel
              </NutanixButton>
            </div>
          </div>
        )}
        <div ref={bottomRef} />
      </div>

      {failed && (
        <NutanixCallout variant="error" role="alert">
          {failed.message}{" "}
          <NutanixButton variant="secondary" size="sm" onClick={() => send(failed.text)} disabled={!!pending || !model}>
            Retry
          </NutanixButton>
        </NutanixCallout>
      )}

      {run && !hasProposal && (
        <div className="chat-run-activity" role="status" aria-live="polite" data-run-id={run.runId}>
          <ChatRunStatus runId={run.runId} created={run.created} runView={runView} />
        </div>
      )}

      <form
        className="chat-input"
        onSubmit={(e) => {
          e.preventDefault();
          void send(input);
        }}
      >
        <label htmlFor="chat-composer" className="visually-hidden">
          Message
        </label>
        <textarea
          id="chat-composer"
          ref={composerRef}
          value={input}
          onChange={(e) => setInput(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.shiftKey) {
              e.preventDefault();
              void send(input);
            }
          }}
          placeholder={model ? "Describe what you want to benchmark…" : "Choose a model to start"}
          rows={3}
          disabled={!!pending}
        />
        <NutanixButton variant="primary" type="submit" disabled={!canSend}>
          {pending ? "Sending…" : "Send"}
        </NutanixButton>
      </form>
      {messages.length > 0 && (
        <NutanixButton variant="ghost" size="sm" onClick={newConversation}>
          New conversation
        </NutanixButton>
      )}
        </div>
      </div>
      {hasProposal && (
        <>
          {isNarrow && proposalDrawerOpen && (
            <div className="chat-proposal-drawer-backdrop" onClick={() => setProposalDrawerOpen(false)} aria-hidden="true" />
          )}
          <aside
            className={`chat-proposal-panel ${proposal?.ready ? "chat-proposal-panel--ready" : "chat-proposal-panel--pending"} ${isNarrow ? "chat-proposal-panel--drawer" : "chat-proposal-panel--desktop"} ${isNarrow && !proposalDrawerOpen ? "chat-proposal-panel--hidden" : ""}`}
            aria-label="Proposed run"
            aria-hidden={isNarrow && !proposalDrawerOpen ? true : undefined}
          >
            {isNarrow && (
              <div className="chat-proposal-drawer-header">
                <span className="help" style={{ fontWeight: 600 }}>Review</span>
                <NutanixButton variant="ghost" size="sm" onClick={() => setProposalDrawerOpen(false)} aria-label="Close review panel">
                  ✕
                </NutanixButton>
              </div>
            )}
            <ProposalCard
              proposal={proposal!}
              local={datasets.statuses[proposal!.dataset.id]}
              downloadError={datasets.requestErrors[proposal!.dataset.id]}
              downloadStarting={!!datasets.starting[proposal!.dataset.id]}
              confirming={confirming}
              confirmError={confirmError}
              onDownload={() => datasets.download(proposal!.dataset.id)}
              onConfirm={confirm}
              onEdit={edit}
              onRequestChange={requestChange}
              run={run}
              runView={runView}
            />
          </aside>
          {isNarrow && !proposalDrawerOpen && (
            <button type="button" className="chat-proposal-drawer-open" onClick={() => setProposalDrawerOpen(true)} aria-label="Open review panel">
              Review proposed run
            </button>
          )}
        </>
      )}
    </div>
  );
}
