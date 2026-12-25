import { createContext, useCallback, useContext, useMemo, useRef, useState } from "react";
import type { ReactNode } from "react";
import { Icon } from "./Icon";
import { cx } from "./core";
import { messageOf } from "../api/client";

interface ToastItem {
  id: number;
  text: string;
  tone: "ok" | "bad";
}

interface ToastApi {
  /** Confirms something that just happened, using the same verb as the button that did it. */
  ok: (text: string) => void;
  /** Reports a failure. Accepts a thrown error and shows its message. */
  error: (err: unknown) => void;
}

const Ctx = createContext<ToastApi>({ ok: () => {}, error: () => {} });

export function useToast(): ToastApi {
  return useContext(Ctx);
}

export function ToastProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<ToastItem[]>([]);
  const next = useRef(1);

  const push = useCallback((text: string, tone: ToastItem["tone"]) => {
    const id = next.current++;
    setItems((cur) => [...cur.slice(-2), { id, text, tone }]);
    setTimeout(() => setItems((cur) => cur.filter((t) => t.id !== id)), tone === "bad" ? 8000 : 4000);
  }, []);

  const api = useMemo<ToastApi>(() => ({ ok: (t) => push(t, "ok"), error: (e) => push(typeof e === "string" ? e : messageOf(e), "bad") }), [push]);

  return (
    <Ctx.Provider value={api}>
      {children}
      <div className="toasts" role="status" aria-live="polite" aria-atomic="false">
        {items.map((t) => (
          <div key={t.id} className={cx("toast", `toast--${t.tone}`)}>
            <Icon name={t.tone === "ok" ? "check" : "warning"} />
            <span>{t.text}</span>
            <button type="button" className="toast__close" aria-label="Dismiss" onClick={() => setItems((cur) => cur.filter((x) => x.id !== t.id))}>
              <Icon name="x" size={14} />
            </button>
          </div>
        ))}
      </div>
    </Ctx.Provider>
  );
}
