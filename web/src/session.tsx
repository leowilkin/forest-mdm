import { useCallback, useEffect, useState, useSyncExternalStore } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError } from "./api/client";
import { api } from "./api/endpoints";
import type { Me, Role } from "./api/types";

export const ROLE_RANK: Record<string, number> = { viewer: 1, operator: 2, admin: 3 };

export function useSetupStatus() {
  return useQuery({ queryKey: ["setup-status"], queryFn: api.setupStatus, staleTime: 60_000 });
}

/** Who is signed in. `null` means nobody; `undefined` means not known yet. */
export function useMe() {
  return useQuery<Me | null>({
    queryKey: ["me"],
    queryFn: async () => {
      try {
        return await api.me();
      } catch (e) {
        if (e instanceof ApiError && e.status === 401) return null;
        throw e;
      }
    },
    staleTime: 5 * 60_000,
  });
}

export function roleAllows(role: string | undefined, need: Role): boolean {
  return (ROLE_RANK[role ?? ""] ?? 0) >= ROLE_RANK[need];
}

/**
 * Returns a function that answers "why can't I?" for a role requirement:
 * null when the signed-in person may do it, otherwise a sentence to show.
 * The server enforces roles regardless; this keeps people from hitting a 403.
 */
export function useCan(): (need: Role) => string | null {
  const { data: me } = useMe();
  const role = me?.role;
  return useCallback(
    (need: Role) => {
      if (roleAllows(role, need)) return null;
      const article = need === "viewer" ? "the viewer" : need === "operator" ? "the operator" : "the admin";
      return `Needs ${article} role. You are signed in as ${role === "operator" ? "an operator" : "a " + (role ?? "viewer")}.`;
    },
    [role],
  );
}

export function useRole(): Role {
  const { data: me } = useMe();
  return (me?.role as Role | undefined) ?? "viewer";
}

export function useSignOut() {
  const qc = useQueryClient();
  return useCallback(async () => {
    try {
      await api.logout();
    } finally {
      qc.clear();
      qc.setQueryData(["me"], null);
    }
  }, [qc]);
}

// ---- theme ----

export type ThemeChoice = "system" | "light" | "dark";
const THEME_KEY = "forest-theme";
const listeners = new Set<() => void>();

function readChoice(): ThemeChoice {
  try {
    const v = localStorage.getItem(THEME_KEY);
    return v === "light" || v === "dark" ? v : "system";
  } catch {
    return "system";
  }
}

function systemDark(): boolean {
  return typeof matchMedia === "function" && matchMedia("(prefers-color-scheme: dark)").matches;
}

function apply(choice: ThemeChoice) {
  const resolved = choice === "system" ? (systemDark() ? "dark" : "light") : choice;
  document.documentElement.setAttribute("data-theme", resolved);
}

export function useTheme(): [ThemeChoice, (c: ThemeChoice) => void] {
  const choice = useSyncExternalStore(
    (cb) => {
      listeners.add(cb);
      return () => listeners.delete(cb);
    },
    readChoice,
    () => "system" as ThemeChoice,
  );
  useEffect(() => {
    apply(choice);
    if (choice !== "system" || typeof matchMedia !== "function") return;
    const mq = matchMedia("(prefers-color-scheme: dark)");
    const onChange = () => apply("system");
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  }, [choice]);
  const set = useCallback((c: ThemeChoice) => {
    try {
      if (c === "system") localStorage.removeItem(THEME_KEY);
      else localStorage.setItem(THEME_KEY, c);
    } catch {
      // private mode: the choice lasts for this page only
    }
    apply(c);
    listeners.forEach((l) => l());
  }, []);
  return [choice, set];
}

/** A value that follows `value` after it has been still for `ms`. */
export function useDebounced<T>(value: T, ms = 250): T {
  const [v, setV] = useState(value);
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms);
    return () => clearTimeout(t);
  }, [value, ms]);
  return v;
}

export function useTitle(title: string) {
  useEffect(() => {
    document.title = title ? `${title} – Forest` : "Forest";
  }, [title]);
}
