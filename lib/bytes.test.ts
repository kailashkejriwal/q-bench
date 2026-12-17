import { describe, expect, it } from "vitest";
import { formatBytes } from "./bytes";
import { formatBytes as formatBytesFromConfig } from "./config";
import { formatBytesHighest } from "./excel";

describe("formatBytes IEC (shared)", () => {
  it("keeps API bytes untouched and formats presentation: 0 B", () => {
    expect(formatBytes(0)).toBe("0 B");
  });

  it("formats bytes under 1 KiB as integer B with space", () => {
    expect(formatBytes(800)).toBe("800 B");
    expect(formatBytes(1)).toBe("1 B");
    expect(formatBytes(999)).toBe("999 B");
    expect(formatBytes(1023)).toBe("1023 B");
  });

  it("picks largest unit >=1 and keeps value <1024", () => {
    expect(formatBytes(1024)).toBe("1 KiB");
    expect(formatBytes(1200)).toBe("1.17 KiB");
    expect(formatBytes(1536)).toBe("1.5 KiB");
    expect(formatBytes(1024 * 1024)).toBe("1 MiB");
    expect(formatBytes(1196006694)).toBe("1.11 GiB");
    expect(formatBytes(8 * 1024 ** 3)).toBe("8 GiB");
    expect(formatBytes(1.5 * 1024 ** 4)).toBe("1.5 TiB");
  });

  it("trims trailing zeros to max 2 decimals with space", () => {
    expect(formatBytes(1024)).toBe("1 KiB"); // 1.00 -> 1
    expect(formatBytes(1536)).toBe("1.5 KiB"); // 1.50 -> 1.5
    expect(formatBytes(1200)).toBe("1.17 KiB"); // keeps 2
    expect(formatBytes(488426700)).toBe("465.8 MiB"); // 465.80 -> 465.8
    expect(formatBytes(480390680576)).toBe("447.4 GiB");
    expect(formatBytes(1234)).toBe("1.21 KiB");
  });

  it("promotes when rounding would give 1024", () => {
    // 1024*1024 -1 = 1048575 -> 1023.999023 KiB rounds to 1024 -> 1 MiB
    expect(formatBytes(1024 * 1024 - 1)).toBe("1 MiB");
    expect(formatBytes(1048575)).toBe("1 MiB");
    // 1 GiB -1
    expect(formatBytes(1024 ** 3 - 1)).toBe("1 GiB");
    expect(formatBytes(1024 ** 3 - 512)).toBe("1 GiB"); // near boundary still promotes if rounds
  });

  it("handles large units up to EiB", () => {
    expect(formatBytes(1024 ** 4)).toBe("1 TiB");
    expect(formatBytes(1024 ** 5)).toBe("1 PiB");
    expect(formatBytes(1024 ** 6)).toBe("1 EiB");
    expect(formatBytes(5 * 1024 ** 6)).toBe("5 EiB");
  });

  it("handles missing/unknown without NaN/Infinity/misleading zero", () => {
    expect(formatBytes(null as unknown as number)).toBe("—");
    expect(formatBytes(undefined as unknown as number)).toBe("—");
    expect(formatBytes(NaN)).toBe("—");
    expect(formatBytes(Infinity)).toBe("—");
    expect(formatBytes(-Infinity)).toBe("—");
    expect(formatBytes("123" as unknown as number)).toBe("—");
  });

  it("preserves sign for negative (defensive)", () => {
    expect(formatBytes(-1024)).toBe("-1 KiB");
    expect(formatBytes(-1536)).toBe("-1.5 KiB");
  });

  it("exposes same behavior via legacy entrypoints", () => {
    expect(formatBytesFromConfig(1200)).toBe("1.17 KiB");
    expect(formatBytesHighest(1200)).toBe("1.17 KiB");
    expect(formatBytesHighest(800)).toBe("800 B");
    expect(formatBytesFromConfig(1196006694)).toBe("1.11 GiB");
  });

  it("does not affect percentage: only bytes are formatted, percent kept separate", () => {
    // Simulate progressText style: bytes formatted, percent integer
    const done = formatBytes(600);
    const total = formatBytes(1200);
    expect(done).toBe("600 B");
    expect(total).toBe("1.17 KiB");
  });
});
