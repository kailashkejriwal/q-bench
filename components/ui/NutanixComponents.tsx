"use client";

import * as React from "react";

/**
 * Nutanix Prism-aligned UI primitives.
 * Tokens follow nutanix.design (Prism Central 2024):
 * - Primary: #0364B8 (Nutanix Blue), hover #024A8A
 * - Neutrals: #F4F5F7 bg, #FFFFFF surface, #D5D9E2 border, #1F2A37 text
 * - Radius: 4px, font: Inter / Nutanix Sans fallback
 * These wrappers keep legacy classNames (button, card, etc.) for test compat
 * while emitting Prism-compliant markup/variants.
 */

export type ButtonVariant = "primary" | "secondary" | "ghost" | "danger";
export type ButtonSize = "sm" | "md";

export function NutanixButton({
  variant = "secondary",
  size = "md",
  className,
  type = "button",
  children,
  ...props
}: React.ButtonHTMLAttributes<HTMLButtonElement> & { variant?: ButtonVariant; size?: ButtonSize }) {
  const cls = ["nui-button", `nui-button--${variant}`, `nui-button--${size}`, "button", variant, size === "sm" ? "run-cancel" : ""]
    .filter(Boolean)
    .concat(className ? [className] : [])
    .join(" ");
  return (
    <button type={type} className={cls} {...props}>
      {children}
    </button>
  );
}

export function NutanixCard({ children, className, ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div className={["nui-card", "card", className].filter(Boolean).join(" ")} {...props}>
      {children}
    </div>
  );
}

export function NutanixCallout({
  variant = "info",
  children,
  className,
  ...props
}: React.HTMLAttributes<HTMLDivElement> & { variant?: "info" | "warning" | "error" | "success" }) {
  return (
    <div className={["nui-callout", "callout", `callout-${variant}`, `nui-callout--${variant}`, className].filter(Boolean).join(" ")} {...props}>
      {children}
    </div>
  );
}

export function NutanixBadge({ variant = "default", children, className, ...props }: React.HTMLAttributes<HTMLSpanElement> & { variant?: "default" | "success" | "warning" | "danger" | "info" }) {
  return (
    <span className={["nui-badge", "status-pill", `nui-badge--${variant}`, className].filter(Boolean).join(" ")} {...props}>
      {children}
    </span>
  );
}

export function NutanixPageHeader({
  title,
  description,
  children,
}: {
  title?: string;
  description?: string;
  children?: React.ReactNode;
}) {
  return (
    <header className="nui-page-header page-header">
      <div className="nui-header-bar nui-header-bar--compact">
        <span className="nui-header-logo" aria-hidden="true">
          <NutanixLogo />
        </span>
        <span className="nui-header-title">Q-Bench</span>
        {title ? (
          <>
            <span className="nui-header-sep" aria-hidden="true" />
            <span className="nui-header-subtitle" aria-hidden="true">
              {title}
            </span>
          </>
        ) : null}
        {children ? <div className="nui-header-actions">{children}</div> : null}
      </div>
      {title ? <h1 className="nui-page-title">{title}</h1> : null}
      {description ? <p className="help nui-page-desc">{description}</p> : null}
    </header>
  );
}

export function NutanixTopNav({ items }: { items: { href: string; label: string; active?: boolean; onClick?: () => void }[] }) {
  return (
    <nav className="nui-topnav top-nav" aria-label="Primary">
      {items.map((it) =>
        it.onClick ? (
          <button
            key={it.label}
            type="button"
            onClick={it.onClick}
            className={`nui-nav-link nav-link ${it.active ? "active" : ""}`}
            aria-current={it.active ? "page" : undefined}
          >
            {it.label}
          </button>
        ) : (
          <a key={it.href} href={it.href} className={`nui-nav-link nav-link ${it.active ? "active" : ""}`} aria-current={it.active ? "page" : undefined}>
            {it.label}
          </a>
        ),
      )}
    </nav>
  );
}

export function NutanixLogo(props: React.SVGProps<SVGSVGElement>) {
  return (
    <svg width="20" height="20" viewBox="0 0 32 32" fill="none" aria-hidden="true" {...props}>
      <rect width="32" height="32" rx="4" fill="#0364B8" />
      <path d="M8 11.5L16 8l8 3.5v9L16 24l-8-3.5v-9z" fill="white" fillOpacity="0.92" />
      <path d="M12 14l4-1.5 4 1.5v5L16 20.5 12 19v-5z" fill="#0364B8" />
    </svg>
  );
}
