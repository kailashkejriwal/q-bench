"use client";

import type { ChatActivity } from "@/lib/types";

/** Backend tool calls that ran while producing a reply, as reported by the service. */
export function ActivityList({ activities }: { activities: ChatActivity[] }) {
  if (activities.length === 0) return null;
  return (
    <details className="activity-list">
      <summary>
        {activities.length} backend {activities.length === 1 ? "lookup" : "lookups"}
      </summary>
      <ul>
        {activities.map((a, i) => (
          <li key={i} className={a.status === "error" ? "activity-error" : undefined}>
            <span aria-hidden="true">{a.status === "error" ? "✕" : "✓"}</span> {a.label}
          </li>
        ))}
      </ul>
    </details>
  );
}
