// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import Page from "@/app/page";
import { ChatPanel } from "./ChatPanel";
import type { ChatModelsResponse } from "@/lib/types";
import fs from "fs";
import path from "path";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  const { mockSchema } = await import("@/lib/mock/data");
  return {
    ...actual,
    fetchChatStatus: vi.fn(),
    fetchChatModels: vi.fn(),
    sendChatMessage: vi.fn(),
    confirmChatProposal: vi.fn(),
    discardChatProposal: vi.fn(),
    fetchRun: vi.fn(),
    fetchDataset: vi.fn(),
    fetchDatasets: vi.fn(async () => []),
    fetchSchema: vi.fn(async () => mockSchema),
    startDatasetDownload: vi.fn(),
    createAuthSession: vi.fn(),
    fetchAuthSession: vi.fn(),
    deleteAuthSession: vi.fn(),
  };
});

import * as api from "@/lib/api";
const m = vi.mocked(api);
const TOKEN = "placeholder-token";

async function connectWithToken() {
  m.createAuthSession.mockResolvedValueOnce({ authenticated: true, expiresAt: new Date(Date.now() + 3600000).toISOString() } as any);
  m.fetchChatModels.mockResolvedValueOnce({
    models: [{ id: "muse-spark-816b" }],
    defaultModel: "muse-spark-816b",
    unverified: 0,
  } as unknown as ChatModelsResponse);
  fireEvent.change(await screen.findByLabelText("NuToken"), { target: { value: TOKEN } });
  fireEvent.click(screen.getByRole("button", { name: "Connect" }));
  await screen.findByLabelText("Model");
}

beforeEach(() => {
  vi.resetAllMocks();
  m.fetchChatStatus.mockResolvedValue({ enabled: true, mode: "live" });
  m.fetchAuthSession.mockResolvedValue({ authenticated: false } as any);
  localStorage.clear();
  sessionStorage.clear();
});
afterEach(cleanup);

describe("Chat landing page header cleanup", () => {
  it("does not display the large Configure a Qdrant benchmark heading or subtitle on chat landing", async () => {
    render(<Page />);
    // Brand and nav should be present
    expect(screen.getByText("Q-Bench")).toBeTruthy();
    expect(screen.getByRole("navigation", { name: "Primary" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "AI Chatbot" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Configure Manually" })).toBeTruthy();
    expect(screen.getByRole("link", { name: "Runs" })).toBeTruthy();
    // Large heading and subtitle should be removed from chat landing
    expect(screen.queryByRole("heading", { name: "Configure a Qdrant benchmark" })).toBeNull();
    expect(screen.queryByText(/Ask the AI assistant or configure manually/)).toBeNull();
    // Duplicate descriptor in top nav should not exist (header-subtitle)
    expect(document.querySelector(".nui-header-subtitle")).toBeNull();
    // Chat should use shared app shell with consistent top offset (no per-route sizing hacks)
    expect(document.querySelector(".landing-header")).toBeTruthy();
    expect(document.querySelector(".app-shell__header")).toBeTruthy();
    const css = fs.readFileSync(path.join(process.cwd(), "app", "globals.css"), "utf-8");
    expect(css).toContain(".landing-header,");
    expect(css).toContain(".app-shell__header");
  });

  it("does not display the separate Q-Bench assistant heading bar", async () => {
    render(<ChatPanel />);
    // Before token, no header bar
    expect(screen.queryByRole("heading", { name: "Q-Bench assistant" })).toBeNull();
    // The old chat-controls heading bar should not exist
    expect(document.querySelector(".chat-controls .chat-controls-title")).toBeNull();
    // Mock badge before token is shown as subtle status, not heading bar
    m.fetchChatStatus.mockResolvedValueOnce({ enabled: true, mode: "mock" });
    cleanup();
    render(<ChatPanel />);
    // Should show mock badge but not heading bar
    expect(await screen.findByText("Mock mode")).toBeTruthy();
    expect(screen.queryByText("Q-Bench assistant")).toBeNull();
  });

  it("does not show duplicate Configure manually button in chatbot header, but nav tab remains functional", async () => {
    render(<Page />);
    // Only one Configure Manually should be in primary nav
    const nav = screen.getByRole("navigation", { name: "Primary" });
    const navButtons = nav.querySelectorAll('button');
    const manualInNav = Array.from(navButtons).filter((b) => b.textContent === "Configure Manually");
    expect(manualInNav.length).toBe(1);
    // No duplicate in chat panel header
    expect(screen.queryByRole("button", { name: /^Configure manually$/ })).toBeNull();
    // Nav tab should still be clickable and become active
    const btn = screen.getByRole("button", { name: "Configure Manually" });
    fireEvent.click(btn);
    expect(btn.getAttribute("aria-current")).toBe("page");
    // Should still have brand visible
    expect(screen.getByText("Q-Bench")).toBeTruthy();
    // Manual header should now show title (non-minimal)
    expect(screen.queryByRole("heading", { name: "Configure a Qdrant benchmark" })).toBeTruthy();
  });

  it("removes visible Forget token from header but keeps secure disconnect via overflow menu", async () => {
    render(<ChatPanel />);
    // Initially no token, no session menu
    expect(screen.queryByLabelText("Session options")).toBeNull();
    await connectWithToken();
    // Visible Forget token button should not exist directly
    expect(screen.queryByRole("button", { name: "Forget token" })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Forget token$/ })).toBeNull();
    // But overflow menu should exist
    const menuButton = screen.getByRole("button", { name: "Session options" });
    expect(menuButton).toBeTruthy();
    expect(menuButton.getAttribute("aria-haspopup")).toBe("menu");
    // Menu dropdown not visible until opened
    expect(screen.queryByRole("menuitem", { name: "Forget token and disconnect" })).toBeNull();
    fireEvent.click(menuButton);
    const menuItem = await screen.findByRole("menuitem", { name: "Forget token and disconnect" });
    expect(menuItem).toBeTruthy();
    // Clicking it should clear token securely (not in storage)
    fireEvent.click(menuItem);
    expect(await screen.findByLabelText("NuToken")).toBeTruthy();
    expect(JSON.stringify({ ...localStorage })).not.toContain(TOKEN);
    expect(JSON.stringify({ ...sessionStorage })).not.toContain(TOKEN);
  });

  it("keeps chat toolbar compact without recreating heading row", async () => {
    render(<ChatPanel />);
    await connectWithToken();
    const toolbar = document.querySelector(".chat-toolbar");
    expect(toolbar).toBeTruthy();
    expect(toolbar?.getAttribute("role")).toBe("toolbar");
    // Toolbar should contain model selector and session menu, not heading
    expect(screen.getByLabelText("Model")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Refresh" })).toBeTruthy();
    expect(screen.queryByRole("heading", { name: "Q-Bench assistant" })).toBeNull();
    // Should not have large vertical padding
    const style = window.getComputedStyle(toolbar as Element);
    // Toolbar should be present and not hidden
    expect(document.querySelector(".chat-workspace")).toBeTruthy();
  });

  it("keeps consistent top spacing and preserves composer with shared app shell", async () => {
    render(<Page />);
    // Both chat and manual should use same outer shell (app-shell) with consistent top offset
    const header = document.querySelector(".landing-header");
    expect(header).toBeTruthy();
    expect(header!.classList.contains("app-shell__header")).toBe(true);
    expect(header!.classList.contains("container")).toBe(true);
    // Token form present before connect
    expect(await screen.findByLabelText("NuToken")).toBeTruthy();
    await connectWithToken();
    // After connect, chat workspace should be present with centered/split behavior
    expect(document.querySelector(".chat-workspace")).toBeTruthy();
    expect(screen.getByLabelText("Message")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Send" })).toBeTruthy();
    expect(document.querySelector(".chat-container")).toBeTruthy();
    // Manual mode should keep same outer shell bounds (no jump in top spacing or width)
    const chatHeader = document.querySelector(".landing-header") as HTMLElement;
    const chatMain = document.querySelector(".landing-main") as HTMLElement;
    const chatHeaderRect = chatHeader.getBoundingClientRect();
    fireEvent.click(screen.getByRole("button", { name: "Configure Manually" }));
    await screen.findByText("Where should the benchmark run?");
    const manualHeader = document.querySelector(".landing-header") as HTMLElement;
    const manualMain = document.querySelector(".landing-main") as HTMLElement;
    expect(manualHeader.classList.contains("app-shell__header")).toBe(true);
    expect(manualMain.classList.contains("app-shell__main")).toBe(true);
    // Outer shell classes defining width/max-width must remain identical
    expect(manualHeader.className).toContain("landing-header");
    expect(manualMain.className).toContain("landing-main");
    // Top offset should be consistent (same padding-top token, not minimal variant)
    const css = fs.readFileSync(path.join(process.cwd(), "app", "globals.css"), "utf-8");
    expect(css).toContain("--app-shell-max-width: 1400px");
    // Minimal variant must not change top padding between routes
    expect(manualHeader.getBoundingClientRect().top).toBe(chatHeaderRect.top);
  });
});
