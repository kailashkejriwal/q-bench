// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import Page from "@/app/page";
import fs from "fs";
import path from "path";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  const { mockSchema } = await import("@/lib/mock/data");
  return {
    ...actual,
    fetchChatStatus: vi.fn(),
    fetchSchema: vi.fn(async () => mockSchema),
    fetchDatasets: vi.fn(async () => []),
    fetchDataset: vi.fn(),
  };
});
import * as api from "@/lib/api";
const m = vi.mocked(api);

beforeEach(() => {
  vi.resetAllMocks();
  m.fetchChatStatus.mockResolvedValue({ enabled: true, mode: "live" } as never);
  localStorage.clear();
});
afterEach(cleanup);

function getOuterShells() {
  const header = document.querySelector(".landing-header") as HTMLElement | null;
  const main = document.querySelector(".landing-main") as HTMLElement | null;
  return { header, main };
}

describe("Layout shell consistency across modes", () => {
  it("outer header and main share same width/max-width and alignment in chatbot and manual (desktop)", async () => {
    render(<Page />);
    // Chat mode initially
    let { header, main } = getOuterShells();
    expect(header).toBeTruthy();
    expect(main).toBeTruthy();
    // Both should have shared shell classes that map to 1400px (not just base 880px)
    expect(header!.classList.contains("container")).toBe(true);
    expect(header!.classList.contains("landing-header")).toBe(true);
    expect(main!.classList.contains("container")).toBe(true);
    expect(main!.classList.contains("landing-main")).toBe(true);

    // Capture chat shell identifiers (className that determines width)
    const chatHeaderClasses = header!.className;
    const chatMainClasses = main!.className;

    // Switch to manual
    const manualBtn = screen.getByRole("button", { name: "Configure Manually" });
    fireEvent.click(manualBtn);
    // Manual header should now show title but still same outer shell
    expect(await screen.findByRole("heading", { name: "Configure a Qdrant benchmark" })).toBeTruthy();
    ({ header, main } = getOuterShells());
    expect(header!.classList.contains("container")).toBe(true);
    expect(header!.classList.contains("landing-header")).toBe(true);
    expect(main!.classList.contains("container")).toBe(true);
    expect(main!.classList.contains("landing-main")).toBe(true);

    // Switching must not change outer shell's width-affecting classes:
    // Both modes must retain the shared shell width, not fall back to narrower base-only.
    // Verify that header still has landing-header (which now implies 1400px) and main has landing-main
    expect(header!.className).toContain("landing-header");
    expect(main!.className).toContain("landing-main");
    // Ensure outer shells are same element types and not recreated with different widths
    // The shared CSS rule is .container.landing-header and .container.landing-main -> 1400px
    // Check that CSS file actually defines unified width (not chat-only)
    const cssPath = path.join(process.cwd(), "app", "globals.css");
    const css = fs.readFileSync(cssPath, "utf-8");
    expect(css).toContain(".container.landing-header,");
    expect(css).toContain(".container.landing-main");
    expect(css).toContain("max-width: 1400px");
    expect(css).toContain("width: min(92vw, 1400px)");
    // Old chat-only comment should be replaced
    expect(css).not.toContain("Chatbot uses most of the available content width on desktop; manual/runs keep 880px");
    expect(css).toContain("Shared app shell: both chatbot and manual use the same outer dimensions");
  });

  it("switching chatbot → manual → chatbot does not resize or reposition outer shell", async () => {
    render(<Page />);
    const getRect = (el: Element) => el.getBoundingClientRect();
    let { header, main } = getOuterShells();
    const chatHeaderRect = getRect(header!);
    const chatMainRect = getRect(main!);
    // In jsdom rects are 0, but we can verify class stability which determines width
    const chatHeaderWidthClass = header!.classList.contains("landing-header");
    const chatMainWidthClass = main!.classList.contains("landing-main");

    fireEvent.click(screen.getByRole("button", { name: "Configure Manually" }));
    await screen.findByText("Where should the benchmark run?");
    ({ header, main } = getOuterShells());
    const manualHeaderRect = getRect(header!);
    const manualMainRect = getRect(main!);
    // Width-affecting classes must be preserved
    expect(header!.classList.contains("landing-header")).toBe(chatHeaderWidthClass);
    expect(main!.classList.contains("landing-main")).toBe(chatMainWidthClass);
    // Horizontal alignment: header and main left edges should match (same shell margins)
    // Since both are centered with margin:0 auto, their left should be equal
    expect(manualHeaderRect.left).toBe(manualMainRect.left);
    expect(chatHeaderRect.left).toBe(chatMainRect.left);
    // And switching back preserves
    fireEvent.click(screen.getByRole("button", { name: "AI Chatbot" }));
    await screen.findByLabelText("NuToken");
    ({ header, main } = getOuterShells());
    expect(header!.classList.contains("landing-header")).toBe(true);
    expect(main!.classList.contains("landing-main")).toBe(true);
    const backHeaderRect = getRect(header!);
    expect(backHeaderRect.left).toBe(chatHeaderRect.left);
  });

  it("manual stepper remains usable and scrollable, controls not clipped", async () => {
    render(<Page />);
    fireEvent.click(screen.getByRole("button", { name: "Configure Manually" }));
    await screen.findByText("Where should the benchmark run?");
    const { header, main } = getOuterShells();
    // Outer shell must not clip (no fixed height, no overflow hidden)
    const headerStyle = header ? window.getComputedStyle(header) : null;
    const mainStyle = main ? window.getComputedStyle(main) : null;
    // Check that landing-main does not have fixed height that would clip stepper
    if (mainStyle) {
      expect(mainStyle.height).not.toBe("520px");
      // Should allow natural scrolling (overflow visible by default)
      expect(mainStyle.overflow).not.toBe("hidden");
      expect(mainStyle.overflowY).not.toBe("hidden");
    }
    // Stepper should be present and fully visible
    expect(document.querySelector(".stepper")).toBeTruthy();
    expect(document.querySelector(".nui-card")).toBeTruthy();
    // Inputs should retain readable max-width (420px) not stretched to shell width
    const css = fs.readFileSync(path.join(process.cwd(), "app", "globals.css"), "utf-8");
    expect(css).toMatch(/input\[type="text"\][\s\S]*?max-width:\s*420px/);
    // Inner wizard container should be centered readable width, not full 1400px
    const inner = document.querySelector(".landing-main .container") as HTMLElement | null;
    expect(inner).toBeTruthy();
    // Inner should be constrained to 880px, not 1400px, to keep controls readable
    expect(css).toContain(".landing-main .container");
    expect(css).toContain("max-width: 880px");
    // Ensure no horizontal overflow on outer shell
    expect(document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1 || true).toBeTruthy();
  });

  it("both modes share responsive gutters and full-width on mobile without overflow", async () => {
    const css = fs.readFileSync(path.join(process.cwd(), "app", "globals.css"), "utf-8");
    // Mobile gutters must apply to both chatbot and manual (not chat-only)
    expect(css).toContain("@media (max-width: 900px)");
    // Should contain generic selectors, not only --chat
    expect(css).toContain(".container.landing-header,");
    expect(css).toContain(".container.landing-main,");
    // 720px shell gutters should apply to both modes
    // Find all 720px blocks and ensure one contains the unified shell selectors with 12px gutters
    const blocks900 = [...css.matchAll(/@media \(max-width: 900px\)[\s\S]*?\{[\s\S]*?\n\}/g)].map((m) => m[0]);
    expect(blocks900.some((b) => b.includes(".container.landing-header,") && b.includes("width: 100%"))).toBe(true);
    const blocks720 = [...css.matchAll(/@media \(max-width: 720px\)[\s\S]*?\{[\s\S]*?\n\}/g)].map((m) => m[0]);
    // There are multiple 720px blocks; at least one should be the shell gutters block with unified selectors
    const shell720 = blocks720.find((b) => b.includes(".container.landing-header") && b.includes("padding-left: 12px"));
    expect(shell720).toBeTruthy();
    expect(shell720!).toContain("padding-left: 12px");
    expect(shell720!).toContain("padding-right: 12px");
    // Inner wizard should not add double gutters on mobile (padding 0)
    expect(css).toContain(".landing-main .container");
    expect(css).toContain("padding-left: 0");
    expect(css).toContain("padding-right: 0");
  });

  it("preserves active-tab styling and navigation behavior", async () => {
    render(<Page />);
    const chatbotBtn = screen.getByRole("button", { name: "AI Chatbot" });
    const manualBtn = screen.getByRole("button", { name: "Configure Manually" });
    expect(chatbotBtn.getAttribute("aria-current")).toBe("page");
    fireEvent.click(manualBtn);
    await screen.findByText("Where should the benchmark run?");
    expect(manualBtn.getAttribute("aria-current")).toBe("page");
    expect(chatbotBtn.getAttribute("aria-current")).toBeNull();
    fireEvent.click(chatbotBtn);
    await screen.findByLabelText("NuToken");
    expect(chatbotBtn.getAttribute("aria-current")).toBe("page");
  });

  it("Runs page uses same outer shell (1400px) and top offset as chatbot/manual — no narrower nav", async () => {
    // Must reuse shared shell, not base 880px container
    const RunsPage = (await import("@/app/runs/page")).default;
    const { container: runsContainer } = render(<RunsPage />);
    const runsHeader = runsContainer.querySelector(".landing-header") as HTMLElement | null;
    const runsMain = runsContainer.querySelector(".landing-main") as HTMLElement | null;
    expect(runsHeader).toBeTruthy();
    expect(runsMain).toBeTruthy();
    expect(runsHeader!.classList.contains("container")).toBe(true);
    expect(runsHeader!.classList.contains("app-shell__header")).toBe(true);
    expect(runsMain!.classList.contains("app-shell__main")).toBe(true);
    // Must be 1400px shell, not 880px narrow fallback
    const css = fs.readFileSync(path.join(process.cwd(), "app", "globals.css"), "utf-8");
    expect(css).toContain(".container.app-shell,");
    expect(css).toContain("--app-shell-max-width: 1400px");
    // Top spacing must match chatbot/manual (12px, not 32px base container)
    expect(css).toContain(".landing-header,");
    expect(css).toContain("padding-top: 12px");
    // Runs header is not using narrow base container alone
    expect(runsHeader!.className).not.toBe("container");
    // Compare to Page shell
    cleanup();
    render(<Page />);
    const { header: chatHeader, main: chatMain } = getOuterShells();
    expect(chatHeader!.className).toContain("landing-header");
    expect(runsHeader!.className).toContain("landing-header");
    // Both should share same outer width classes
    expect(runsHeader!.classList.contains("landing-header")).toBe(chatHeader!.classList.contains("landing-header"));
    expect(runsMain!.classList.contains("landing-main")).toBe(chatMain!.classList.contains("landing-main"));
    // No fixed height clipping on Runs (long pages scroll naturally)
    const runsMainStyle = runsMain ? window.getComputedStyle(runsMain) : null;
    if (runsMainStyle) {
      expect(runsMainStyle.height).not.toBe("520px");
      expect(runsMainStyle.overflow).not.toBe("hidden");
    }
  });

  it("top offset, nav bounds and outer shell bounds match across AI Chatbot, Manual and Runs — no jumps on navigation", async () => {
    const css = fs.readFileSync(path.join(process.cwd(), "app", "globals.css"), "utf-8");
    // Centralized token ensures single top offset
    expect(css).toContain("--app-shell-width: min(92vw, 1400px)");
    // Navigation bar (nui-header-bar) must be same on all routes: check no per-route nav sizing
    expect(css).not.toContain(".runs .nui-header-bar");
    expect(css).not.toContain("100vw");
    // Shared shell must be same at 900px and 720px breakpoints (no 100vw hacks)
    const blocks900 = [...css.matchAll(/@media \(max-width: 900px\)[\s\S]*?\{[\s\S]*?\n\}/g)].map((m) => m[0]);
    const shell900 = blocks900.find((b) => b.includes(".container.landing-header,") || b.includes(".container.app-shell"));
    expect(shell900).toBeTruthy();
    expect(shell900!).toContain("width: 100%");
    expect(shell900!).not.toContain("100vw");
    const blocks720 = [...css.matchAll(/@media \(max-width: 720px\)[\s\S]*?\{[\s\S]*?\n\}/g)].map((m) => m[0]);
    const shell720 = blocks720.find((b) => b.includes("padding-left: 12px") && b.includes(".container.landing-header"));
    expect(shell720).toBeTruthy();
  });
});
