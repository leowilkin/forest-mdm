import { useEffect, useId, useRef, useState } from "react";
import type { ButtonHTMLAttributes, ReactNode } from "react";
import { Link } from "react-router-dom";
import type { LinkProps } from "react-router-dom";
import { Icon } from "./Icon";
import type { IconName } from "./Icon";
import { platformIcon, platformLabel } from "../lib/platform";

export function cx(...parts: (string | false | null | undefined)[]): string {
  return parts.filter(Boolean).join(" ");
}

export type Tone = "ok" | "warn" | "bad" | "info" | "muted";

interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: "primary" | "secondary" | "ghost" | "danger";
  size?: "sm" | "md" | "lg";
  icon?: IconName;
  busy?: boolean;
  /**
   * Why this action is not available (usually a role). The button stays
   * focusable so the reason can be read on hover and focus, but does nothing.
   */
  blocked?: string | null | false;
}

export function Button({ variant = "secondary", size = "md", icon, busy, blocked, className, children, onClick, type, ...rest }: ButtonProps) {
  const tipId = useId();
  const off = Boolean(blocked) || busy;
  return (
    <button
      {...rest}
      type={blocked ? "button" : (type ?? "button")}
      className={cx("btn", `btn--${variant}`, size !== "md" && `btn--${size}`, blocked && "btn--blocked", className)}
      aria-disabled={off || undefined}
      aria-busy={busy || undefined}
      aria-describedby={blocked ? tipId : rest["aria-describedby"]}
      onClick={(e) => {
        if (off) {
          e.preventDefault();
          return;
        }
        onClick?.(e);
      }}
    >
      {busy ? <Spinner size={16} /> : icon ? <Icon name={icon} size={size === "sm" ? 16 : 18} /> : null}
      {children ? <span>{children}</span> : null}
      {blocked ? (
        <span className="tip" role="tooltip" id={tipId}>
          {blocked}
        </span>
      ) : null}
    </button>
  );
}

export function LinkButton({
  variant = "secondary",
  size = "md",
  icon,
  className,
  children,
  ...rest
}: LinkProps & { variant?: ButtonProps["variant"]; size?: ButtonProps["size"]; icon?: IconName }) {
  return (
    <Link {...rest} className={cx("btn", `btn--${variant}`, size !== "md" && `btn--${size}`, className)}>
      {icon ? <Icon name={icon} size={18} /> : null}
      <span>{children}</span>
    </Link>
  );
}

export function IconButton({
  icon,
  label,
  className,
  blocked,
  onClick,
  ...rest
}: Omit<ButtonHTMLAttributes<HTMLButtonElement>, "children"> & { icon: IconName; label: string; blocked?: string | null | false }) {
  return (
    <button
      type="button"
      {...rest}
      className={cx("iconbtn", blocked && "btn--blocked", className)}
      aria-label={blocked ? `${label}. ${blocked}` : label}
      aria-disabled={blocked ? true : undefined}
      title={blocked ? blocked : label}
      onClick={(e) => {
        if (blocked) return;
        onClick?.(e);
      }}
    >
      <Icon name={icon} />
    </button>
  );
}

export function Spinner({ size = 18, label }: { size?: number; label?: string }) {
  return (
    <svg className="spinner" width={size} height={size} viewBox="0 0 20 20" role={label ? "img" : undefined} aria-label={label} aria-hidden={label ? undefined : true}>
      <circle cx="10" cy="10" r="7.500" fill="none" strokeWidth="2.200" className="spinner__track" />
      <path d="M10 2.500a7.500 7.500 0 0 1 7.500 7.500" fill="none" strokeWidth="2.200" strokeLinecap="round" />
    </svg>
  );
}

export function Loading({ label = "Loading" }: { label?: string }) {
  return (
    <div className="loading" role="status">
      <Spinner />
      <span>{label}…</span>
    </div>
  );
}

export function Badge({ tone = "muted", children, icon }: { tone?: Tone; children: ReactNode; icon?: IconName }) {
  return (
    <span className={cx("badge", `badge--${tone}`)}>
      {icon ? <Icon name={icon} size={13} /> : <span className="badge__dot" aria-hidden="true" />}
      {children}
    </span>
  );
}

export function PlatformTag({ platform, muted }: { platform: string; muted?: boolean }) {
  return (
    <span className={cx("ptag", muted && "ptag--off")}>
      <Icon name={platformIcon(platform)} size={15} />
      {platformLabel(platform)}
    </span>
  );
}

export function Note({ tone = "info", title, children }: { tone?: "info" | "warning" | "success" | "danger"; title?: string; children: ReactNode }) {
  const icon: IconName = tone === "warning" || tone === "danger" ? "warning" : tone === "success" ? "check" : "info";
  return (
    <div className={cx("note", `note--${tone}`)} role={tone === "danger" ? "alert" : undefined}>
      <Icon name={icon} />
      <div className="note__body">
        {title ? <p className="note__title">{title}</p> : null}
        {children}
      </div>
    </div>
  );
}

/** For a request that failed: says what happened and offers the way forward. */
export function ErrorNote({ error, retry }: { error: unknown; retry?: () => void }) {
  const message = error instanceof Error && error.message ? error.message : "Something went wrong.";
  return (
    <Note tone="danger">
      <p>{message}</p>
      {retry ? (
        <p>
          <Button size="sm" onClick={retry} icon="refresh">
            Try again
          </Button>
        </p>
      ) : null}
    </Note>
  );
}

export function EmptyState({ icon = "device", title, children, actions }: { icon?: IconName; title: string; children?: ReactNode; actions?: ReactNode }) {
  return (
    <div className="empty">
      <div className="empty__icon" aria-hidden="true">
        <Icon name={icon} size={26} />
      </div>
      <h2 className="empty__title">{title}</h2>
      {children ? <div className="empty__text">{children}</div> : null}
      {actions ? <div className="empty__actions">{actions}</div> : null}
    </div>
  );
}

export function PageHeader({ title, lead, actions, back }: { title: ReactNode; lead?: ReactNode; actions?: ReactNode; back?: { to: string; label: string } }) {
  return (
    <header className="pagehead">
      <div className="pagehead__text">
        {back ? (
          <Link to={back.to} className="backlink">
            <Icon name="chevronLeft" size={15} />
            {back.label}
          </Link>
        ) : null}
        <h1>{title}</h1>
        {lead ? <p className="pagehead__lead">{lead}</p> : null}
      </div>
      {actions ? <div className="pagehead__actions">{actions}</div> : null}
    </header>
  );
}

export function Card({ title, actions, children, className, flush }: { title?: ReactNode; actions?: ReactNode; children: ReactNode; className?: string; flush?: boolean }) {
  return (
    <section className={cx("card", flush && "card--flush", className)}>
      {title || actions ? (
        <div className="card__head">
          {title ? <h2 className="card__title">{title}</h2> : <span />}
          {actions}
        </div>
      ) : null}
      {children}
    </section>
  );
}

async function writeClipboard(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // fall through to the selection-based copy
  }
  // Plain-http installs (a LAN address) have no clipboard API; this still works there.
  const ta = document.createElement("textarea");
  ta.value = text;
  ta.setAttribute("readonly", "");
  ta.style.position = "fixed";
  ta.style.opacity = "0";
  document.body.appendChild(ta);
  ta.select();
  let ok: boolean;
  try {
    ok = document.execCommand("copy");
  } catch {
    ok = false;
  }
  ta.remove();
  return ok;
}

export function useCopy(): [state: "idle" | "copied" | "failed", copy: (text: string) => void] {
  const [state, setState] = useState<"idle" | "copied" | "failed">("idle");
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  const copy = (text: string) => {
    void writeClipboard(text).then((ok) => {
      setState(ok ? "copied" : "failed");
      clearTimeout(timer.current);
      timer.current = setTimeout(() => setState("idle"), 2200);
    });
  };
  return [state, copy];
}

export function CopyButton({ value, label = "Copy", size = "sm", variant = "secondary" }: { value: string; label?: string; size?: "sm" | "md"; variant?: ButtonProps["variant"] }) {
  const [state, copy] = useCopy();
  return (
    <Button size={size} variant={variant} icon={state === "copied" ? "check" : "copy"} onClick={() => copy(value)}>
      <span aria-live="polite">{state === "copied" ? "Copied" : state === "failed" ? "Select and copy by hand" : label}</span>
    </Button>
  );
}

/** A value to copy: shown in full, selectable, with a copy button. */
export function CopyField({ label, value, multiline }: { label?: string; value: string; multiline?: boolean }) {
  const id = useId();
  const long = multiline ?? (value.includes("\n") || value.length > 64);
  return (
    <div className="copyfield">
      {label ? (
        <span className="copyfield__label" id={id}>
          {label}
        </span>
      ) : null}
      <div className={cx("copyfield__row", long && "copyfield__row--block")}>
        <code className="copyfield__value" tabIndex={0} aria-labelledby={label ? id : undefined}>
          {value}
        </code>
        <CopyButton value={value} />
      </div>
    </div>
  );
}

/** Raw data lives behind a disclosure; it is never the first thing shown. */
export function RawDisclosure({ data, label = "View raw data" }: { data: unknown; label?: string }) {
  return (
    <details className="raw">
      <summary>{label}</summary>
      <pre tabIndex={0}>{typeof data === "string" ? data : JSON.stringify(data, null, 2)}</pre>
    </details>
  );
}

export function Pagination({ total, limit, offset, onChange, noun = "result" }: { total: number; limit: number; offset: number; onChange: (offset: number) => void; noun?: string }) {
  if (total <= limit && offset === 0) {
    return total > 0 ? (
      <p className="pager__count">
        {total.toLocaleString("en")} {total === 1 ? noun : noun + "s"}
      </p>
    ) : null;
  }
  const from = Math.min(offset + 1, total);
  const to = Math.min(offset + limit, total);
  return (
    <nav className="pager" aria-label="Pages">
      <p className="pager__count">
        {from.toLocaleString("en")}–{to.toLocaleString("en")} of {total.toLocaleString("en")} {noun}s
      </p>
      <div className="pager__btns">
        <Button size="sm" icon="chevronLeft" disabled={offset <= 0} onClick={() => onChange(Math.max(0, offset - limit))}>
          Previous
        </Button>
        <Button size="sm" disabled={to >= total} onClick={() => onChange(offset + limit)}>
          Next
        </Button>
      </div>
    </nav>
  );
}

/** A short definition list: label on the left, value on the right. Empty values are left out. */
export function Facts({ rows }: { rows: [label: string, value: ReactNode][] }) {
  const shown = rows.filter(([, v]) => v !== "" && v !== null && v !== undefined && v !== false);
  if (shown.length === 0) return null;
  return (
    <dl className="facts">
      {shown.map(([k, v]) => (
        <div className="facts__row" key={k}>
          <dt>{k}</dt>
          <dd>{v}</dd>
        </div>
      ))}
    </dl>
  );
}
