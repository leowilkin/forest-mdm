import { useEffect, useId, useRef, useState } from "react";
import type { KeyboardEvent } from "react";
import { Icon } from "./Icon";
import type { IconName } from "./Icon";
import { cx } from "./core";

export interface MenuItem {
  id: string;
  label: string;
  icon?: IconName;
  danger?: boolean;
  /** Reason the item cannot be used; it stays listed so people can see why. */
  blocked?: string | null | false;
  onSelect: () => void;
}

/** A button that opens a menu of actions. Arrow keys move, Escape closes, focus returns to the button. */
export function Menu({ label, items, icon, variant = "secondary", align = "end", iconOnly }: { label: string; items: MenuItem[]; icon?: IconName; variant?: "secondary" | "ghost"; align?: "start" | "end"; iconOnly?: boolean }) {
  const [open, setOpen] = useState(false);
  const wrap = useRef<HTMLDivElement>(null);
  const btn = useRef<HTMLButtonElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const id = useId();

  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (!wrap.current?.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener("mousedown", onDown);
    list.current?.querySelector<HTMLElement>('[role="menuitem"]')?.focus();
    return () => document.removeEventListener("mousedown", onDown);
  }, [open]);

  const close = (refocus = true) => {
    setOpen(false);
    if (refocus) btn.current?.focus();
  };

  const onKey = (e: KeyboardEvent) => {
    const els = Array.from(list.current?.querySelectorAll<HTMLElement>('[role="menuitem"]') ?? []);
    const i = els.indexOf(document.activeElement as HTMLElement);
    if (e.key === "ArrowDown") {
      e.preventDefault();
      els[(i + 1) % els.length]?.focus();
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      els[(i - 1 + els.length) % els.length]?.focus();
    } else if (e.key === "Home") {
      e.preventDefault();
      els[0]?.focus();
    } else if (e.key === "End") {
      e.preventDefault();
      els[els.length - 1]?.focus();
    } else if (e.key === "Escape") {
      e.preventDefault();
      close();
    } else if (e.key === "Tab") {
      setOpen(false);
    }
  };

  return (
    <div className="menu" ref={wrap}>
      <button
        ref={btn}
        type="button"
        className={iconOnly ? "iconbtn" : cx("btn", `btn--${variant}`)}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        aria-label={iconOnly ? label : undefined}
        onClick={() => setOpen((o) => !o)}
        onKeyDown={(e) => {
          if (e.key === "ArrowDown" && !open) {
            e.preventDefault();
            setOpen(true);
          }
        }}
      >
        {icon ? <Icon name={icon} /> : null}
        {iconOnly ? null : <span>{label}</span>}
        {iconOnly ? null : <Icon name="chevronDown" size={14} />}
      </button>
      {open ? (
        <div className={cx("menu__list", `menu__list--${align}`)} role="menu" id={id} aria-label={label} ref={list} onKeyDown={onKey}>
          {items.map((it) => (
            <button
              key={it.id}
              type="button"
              role="menuitem"
              tabIndex={-1}
              className={cx("menu__item", it.danger && "menu__item--danger", it.blocked && "menu__item--blocked")}
              aria-disabled={it.blocked ? true : undefined}
              onClick={() => {
                if (it.blocked) return;
                close();
                it.onSelect();
              }}
            >
              {it.icon ? <Icon name={it.icon} /> : null}
              <span className="menu__text">
                {it.label}
                {it.blocked ? <span className="menu__why">{it.blocked}</span> : null}
              </span>
            </button>
          ))}
        </div>
      ) : null}
    </div>
  );
}
