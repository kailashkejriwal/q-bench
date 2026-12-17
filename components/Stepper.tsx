"use client";

import type { StepMeta } from "@/lib/config";

interface Props {
  steps: StepMeta[];
  current: number;
  completed: boolean[];
  reachable: boolean[];
  onSelect: (index: number) => void;
}

export function Stepper({ steps, current, completed, reachable, onSelect }: Props) {
  const step = steps[current];
  return (
    <nav aria-label="Benchmark configuration progress" className="stepper">
      <div className="stepper-compact" aria-hidden="true">
        <span>
          Step {current + 1} of {steps.length} · <strong>{step.title}</strong>
        </span>
        <div className="progress-track">
          <div className="progress-fill" style={{ width: `${((current + 1) / steps.length) * 100}%` }} />
        </div>
      </div>
      <ol className="stepper-list">
        {steps.map((s, i) => {
          const state = i === current ? "current" : completed[i] ? "complete" : "upcoming";
          return (
            <li key={s.id} className={`stepper-item ${state}`}>
              <button
                type="button"
                onClick={() => onSelect(i)}
                disabled={!reachable[i]}
                aria-current={i === current ? "step" : undefined}
              >
                <span className="stepper-index" aria-hidden="true">
                  {state === "complete" ? "✓" : i + 1}
                </span>
                <span className="stepper-label">
                  {s.title}
                  <span className="visually-hidden">
                    {state === "complete" ? " (completed)" : state === "current" ? " (current step)" : ""}
                  </span>
                </span>
              </button>
            </li>
          );
        })}
      </ol>
    </nav>
  );
}
