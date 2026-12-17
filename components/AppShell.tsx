"use client";

import * as React from "react";

/**
 * Single shared app shell for all routes.
 * - Consistent outer width/max-width/margins/gutters (1400px reference, same as chatbot)
 * - Consistent top offset (12px) and nav bounds across routes
 * - Keeps navigation width/height/alignment/position stable
 * Inner content may be narrower (e.g. 880px readable) but must not resize outer shell.
 */
export function AppShell({
  header,
  children,
  mainClassName,
}: {
  header: React.ReactNode;
  children: React.ReactNode;
  mainClassName?: string;
}) {
  return (
    <>
      <div className="container app-shell app-shell__header landing-header">{header}</div>
      <main className={["container", "app-shell", "app-shell__main", "landing-main", mainClassName].filter(Boolean).join(" ")}>{children}</main>
    </>
  );
}

export function AppShellHeader({ children }: { children: React.ReactNode }) {
  return <div className="container app-shell app-shell__header landing-header">{children}</div>;
}
export function AppShellMain({ children }: { children: React.ReactNode }) {
  return <main className="container app-shell app-shell__main landing-main">{children}</main>;
}
