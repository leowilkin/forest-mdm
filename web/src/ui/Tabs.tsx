import { useRef } from "react";
import type { KeyboardEvent, ReactNode } from "react";
import { cx } from "./core";

export interface TabDef {
  id: string;
  label: string;
  count?: number;
}

/** An ARIA tab list with arrow-key movement. The caller renders the panel with <TabPanel>. */
export function Tabs({ tabs, value, onChange, label, idBase }: { tabs: TabDef[]; value: string; onChange: (id: string) => void; label: string; idBase: string }) {
  const refs = useRef<Record<string, HTMLButtonElement | null>>({});
  const onKey = (e: KeyboardEvent) => {
    const i = tabs.findIndex((t) => t.id === value);
    let j: number;
    if (e.key === "ArrowRight") j = (i + 1) % tabs.length;
    else if (e.key === "ArrowLeft") j = (i - 1 + tabs.length) % tabs.length;
    else if (e.key === "Home") j = 0;
    else if (e.key === "End") j = tabs.length - 1;
    else return;
    e.preventDefault();
    onChange(tabs[j].id);
    refs.current[tabs[j].id]?.focus();
  };
  return (
    <div className="tabs" role="tablist" aria-label={label} onKeyDown={onKey}>
      {tabs.map((t) => (
        <button
          key={t.id}
          ref={(el) => {
            refs.current[t.id] = el;
          }}
          role="tab"
          type="button"
          id={`${idBase}-tab-${t.id}`}
          aria-selected={t.id === value}
          aria-controls={`${idBase}-panel-${t.id}`}
          tabIndex={t.id === value ? 0 : -1}
          className={cx("tabs__tab", t.id === value && "tabs__tab--on")}
          onClick={() => onChange(t.id)}
        >
          {t.label}
          {t.count !== undefined ? <span className="tabs__count">{t.count}</span> : null}
        </button>
      ))}
    </div>
  );
}

export function TabPanel({ id, idBase, children }: { id: string; idBase: string; children: ReactNode }) {
  return (
    <div role="tabpanel" id={`${idBase}-panel-${id}`} aria-labelledby={`${idBase}-tab-${id}`} tabIndex={0} className="tabpanel">
      {children}
    </div>
  );
}
