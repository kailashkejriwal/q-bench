function ordinal(n: number): string {
  const s = n % 10;
  const t = n % 100;
  if (t >= 11 && t <= 13) return `${n}th`;
  if (s === 1) return `${n}st`;
  if (s === 2) return `${n}nd`;
  if (s === 3) return `${n}rd`;
  return `${n}th`;
}

export function formatExpandedDate(iso?: string): string {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const day = ordinal(d.getDate());
  const month = d.toLocaleString("en-GB", { month: "long" });
  const year = d.getFullYear();
  let hours = d.getHours();
  const minutes = d.getMinutes().toString().padStart(2, "0");
  const ampm = hours >= 12 ? "PM" : "AM";
  hours = hours % 12;
  if (hours === 0) hours = 12;
  const tz = Intl.DateTimeFormat().resolvedOptions().timeZone || "Local";
  // Use short timezone name if available
  let tzAbbr = "";
  try {
    const parts = new Intl.DateTimeFormat("en-US", { timeZoneName: "short" }).formatToParts(d);
    const tzPart = parts.find((p) => p.type === "timeZoneName");
    if (tzPart) tzAbbr = tzPart.value;
  } catch {}
  const tzLabel = tzAbbr ? `${tzAbbr} (${tz})` : tz;
  return `${day} ${month} ${year}, ${hours}:${minutes} ${ampm} — ${tzLabel}`;
}

export function formatTimeShort(iso?: string): string {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString();
}
