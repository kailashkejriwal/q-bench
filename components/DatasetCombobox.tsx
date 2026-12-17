"use client";

import { useId, useMemo, useRef, useState } from "react";
import { formatCount } from "@/lib/config";
import type { Dataset } from "@/lib/types";

export function describeVectors(d: Dataset): string {
  return d.vectors
    .map((v) => {
      if (v.kind === "sparse") {
        const enc = v.sparse?.encoder ? ` ${v.sparse.encoder}` : "";
        return `sparse${enc} (${v.name})`;
      }
      return `dense ${v.dimensions ?? "?"}d${v.distance ? ` ${v.distance}` : ""} (${v.name})`;
    })
    .join(" + ");
}

interface Props {
  datasets: Dataset[];
  selectedId: string | null;
  onSelect: (dataset: Dataset) => void;
  invalid?: boolean;
  describedBy?: string;
  /** Reason an option can't be chosen yet (e.g. not downloaded), or null when selectable. */
  unavailableReason?: (dataset: Dataset) => string | null;
}

export function DatasetCombobox({ datasets, selectedId, onSelect, invalid, describedBy, unavailableReason }: Props) {
  const id = useId();
  const listId = `${id}-list`;
  const selected = datasets.find((d) => d.id === selectedId) ?? null;
  const [query, setQuery] = useState("");
  const [open, setOpen] = useState(false);
  const [active, setActive] = useState(0);
  const inputRef = useRef<HTMLInputElement>(null);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return datasets;
    return datasets.filter((d) => `${d.name} ${d.description ?? ""}`.toLowerCase().includes(q));
  }, [datasets, query]);

  const choose = (d: Dataset) => {
    if (unavailableReason?.(d)) return;
    onSelect(d);
    setQuery("");
    setOpen(false);
  };

  const onKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "ArrowDown") {
      e.preventDefault();
      if (!open) setOpen(true);
      else setActive((a) => Math.min(a + 1, filtered.length - 1));
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      setActive((a) => Math.max(a - 1, 0));
    } else if (e.key === "Enter" && open && filtered[active]) {
      e.preventDefault();
      choose(filtered[active]);
    } else if (e.key === "Escape") {
      setOpen(false);
      setQuery("");
    }
  };

  return (
    <div className="combobox">
      <label htmlFor={id} className="field-label">
        Dataset
      </label>
      <input
        ref={inputRef}
        id={id}
        role="combobox"
        aria-expanded={open}
        aria-controls={listId}
        aria-autocomplete="list"
        aria-activedescendant={open && filtered[active] ? `${id}-opt-${filtered[active].id}` : undefined}
        aria-invalid={invalid}
        aria-describedby={describedBy}
        autoComplete="off"
        placeholder={selected ? selected.name : "Search datasets…"}
        value={open ? query : selected?.name ?? ""}
        onChange={(e) => {
          setQuery(e.target.value);
          setActive(0);
          setOpen(true);
        }}
        onFocus={() => {
          setQuery("");
          setOpen(true);
        }}
        onClick={() => setOpen(true)}
        onBlur={() => setTimeout(() => setOpen(false), 120)}
        onKeyDown={onKeyDown}
      />
      {open && (
        <ul id={listId} role="listbox" className="combobox-list" aria-label="Datasets">
          {filtered.length === 0 && <li className="combobox-empty">No datasets match “{query}”.</li>}
          {filtered.map((d, i) => {
            const reason = unavailableReason?.(d) ?? null;
            return (
              <li
                key={d.id}
                id={`${id}-opt-${d.id}`}
                role="option"
                aria-selected={d.id === selectedId}
                aria-disabled={reason ? true : undefined}
                className={`combobox-option${i === active ? " active" : ""}${reason ? " unavailable" : ""}`}
                onMouseDown={(e) => e.preventDefault()}
                onMouseEnter={() => setActive(i)}
                onClick={() => choose(d)}
              >
                <span className="option-name">
                  {d.id === selectedId && <span aria-hidden="true">✓ </span>}
                  {d.name}
                </span>
                <span className="option-meta">
                  {formatCount(d.vectorCount)} vectors · {describeVectors(d)}
                  {d.supportsFiltering ? " · filterable" : ""}
                </span>
                {reason && <span className="option-meta option-reason">{reason}</span>}
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}
