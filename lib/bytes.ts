export const BYTE_UNITS = ["B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB"] as const;

export type ByteUnit = (typeof BYTE_UNITS)[number];

/**
 * Format byte counts using IEC binary units (base-1024).
 * - Picks the largest unit where value >=1 and <1024 (e.g. 1200 B → 1.17 KiB).
 * - Promotes to next unit if rounding to 2 decimals would give 1024 (e.g. 1048575 B → 1 MiB).
 * - Shows max 2 decimals, trimming trailing zeros (1.00 → 1, 1.10 → 1.1).
 * - Bytes (B) shown as integer without decimals.
 * - Handles missing/unknown: null/undefined/NaN/Infinity → "—" (never misleading 0 B).
 * - Negative values preserved with leading "-".
 */
export function formatBytes(bytes: number | null | undefined): string {
  if (bytes == null || typeof bytes !== "number" || !Number.isFinite(bytes)) return "—";
  if (bytes === 0) return "0 B";
  const sign = bytes < 0 ? "-" : "";
  let abs = Math.abs(bytes);
  const units = BYTE_UNITS;
  let unitIdx = 0;
  let value = abs;
  while (value >= 1024 && unitIdx < units.length - 1) {
    value /= 1024;
    unitIdx++;
  }
  if (unitIdx === 0) {
    return `${sign}${Math.round(value)} ${units[unitIdx]}`;
  }
  let rounded = Math.round(value * 100) / 100;
  while (rounded >= 1024 && unitIdx < units.length - 1) {
    value /= 1024;
    unitIdx++;
    rounded = Math.round(value * 100) / 100;
  }
  let s = rounded.toFixed(2);
  s = s.replace(/(\.\d*?)0+$/, "$1").replace(/\.$/, "");
  return `${sign}${s} ${units[unitIdx]}`;
}

/** Alias for backwards compatibility; same IEC logic (highest unit, trimmed). */
export const formatBytesHighest = formatBytes;
