import { useEffect, useRef, useState } from "react";
import { NavLink, Outlet, useLocation, useNavigate } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { api } from "./api/endpoints";
import { roleAllows, useDebounced, useMe, useSignOut, useTheme } from "./session";
import type { ThemeChoice } from "./session";
import { ROLE_LABEL } from "./lib/labels";
import { platformIcon, platformLabel } from "./lib/platform";
import { Icon, Logo, Rings } from "./ui/Icon";
import type { IconName } from "./ui/Icon";
import { IconButton, cx } from "./ui/core";
import { guideProgress } from "./guide/GuideView";
import { ownerOf } from "./screens/shared";

interface NavItem {
  to: string;
  label: string;
  icon: IconName;
  end?: boolean;
  admin?: boolean;
  /** Not shown to viewers: the API refuses them the whole section. */
  operator?: boolean;
  keywords?: string;
}

const MAIN: NavItem[] = [
  { to: "/", label: "Overview", icon: "home", end: true, keywords: "dashboard home" },
  { to: "/devices", label: "Devices", icon: "device", keywords: "computers phones fleet" },
  { to: "/people", label: "People", icon: "user", keywords: "owners users teams staff assigned" },
  { to: "/groups", label: "Groups", icon: "group" },
  { to: "/policies", label: "Policies", icon: "shield", keywords: "settings compliance rules" },
  { to: "/apps", label: "Apps", icon: "upload", keywords: "ipa library deploy kiosk install update" },
  { to: "/scripts", label: "Scripts", icon: "terminal", operator: true },
  { to: "/software", label: "Software", icon: "box", keywords: "apps packages inventory" },
  { to: "/commands", label: "Commands", icon: "list", keywords: "history actions" },
];

const ADMIN: NavItem[] = [
  { to: "/enrollment", label: "Enrollment", icon: "link", keywords: "links tokens qr join" },
  { to: "/setup", label: "Setup", icon: "trail", keywords: "guide platforms apple windows android agent" },
  { to: "/audit", label: "Audit log", icon: "clock", admin: true, keywords: "history changes" },
  { to: "/settings", label: "Settings", icon: "settings", keywords: "users tokens api mcp password" },
];

const THEME_NEXT: Record<ThemeChoice, ThemeChoice> = { system: "light", light: "dark", dark: "system" };
const THEME_ICON: Record<ThemeChoice, IconName> = { system: "auto", light: "sun", dark: "moon" };
const THEME_LABEL: Record<ThemeChoice, string> = { system: "Theme: follows system", light: "Theme: light", dark: "Theme: dark" };

function Nav({ onNavigate, onSearch }: { onNavigate?: () => void; onSearch: () => void }) {
  const { data: me } = useMe();
  const signOut = useSignOut();
  const [theme, setTheme] = useTheme();
  const guides = useQuery({ queryKey: ["guides"], queryFn: api.guides, staleTime: 30_000 });
  const instance = guides.data?.items.find((g) => g.id === "instance");
  const setup = instance && instance.state !== "ready" ? guideProgress(instance) : null;
  const isAdmin = roleAllows(me?.role, "admin");
  const isOperator = roleAllows(me?.role, "operator");

  const link = (it: NavItem) => (
    <li key={it.to}>
      <NavLink to={it.to} end={it.end} className={({ isActive }) => cx("nav__link", isActive && "nav__link--on")} onClick={onNavigate}>
        <Icon name={it.icon} />
        <span>{it.label}</span>
        {it.to === "/setup" && setup ? (
          <span className="nav__progress" title={`${setup.done} of ${setup.total} setup steps done`}>
            <Rings total={setup.total} done={setup.done} size={20} />
            <span className="sr-only">
              {setup.done} of {setup.total} steps done
            </span>
          </span>
        ) : null}
      </NavLink>
    </li>
  );

  return (
    <div className="nav">
      <NavLink to="/" className="nav__brand" onClick={onNavigate}>
        <Logo size={30} />
        <span>Forest</span>
      </NavLink>
      <button type="button" className="nav__search" onClick={onSearch}>
        <Icon name="search" size={16} />
        <span>Search or jump to</span>
        <kbd aria-hidden="true">{navigator.platform?.startsWith("Mac") ? "⌘K" : "Ctrl K"}</kbd>
      </button>
      <nav aria-label="Main">
        <ul className="nav__list">{MAIN.filter((it) => !it.operator || isOperator).map(link)}</ul>
        <ul className="nav__list nav__list--second">{ADMIN.filter((it) => !it.admin || isAdmin).map(link)}</ul>
      </nav>
      <div className="nav__foot">
        <div className="nav__user">
          <span className="nav__avatar" aria-hidden="true">
            {(me?.name || "?").trim().charAt(0).toUpperCase()}
          </span>
          <span className="nav__who">
            <span className="nav__name">{me?.name || "Signed in"}</span>
            <span className="nav__role">{ROLE_LABEL[me?.role ?? ""] ?? me?.role}</span>
          </span>
        </div>
        <div className="nav__tools">
          <IconButton icon={THEME_ICON[theme]} label={`${THEME_LABEL[theme]}. Switch theme`} onClick={() => setTheme(THEME_NEXT[theme])} />
          <IconButton icon="signout" label="Sign out" onClick={() => void signOut()} />
        </div>
      </div>
    </div>
  );
}

/** Quick search: jump to a screen or a device from anywhere. */
function Palette({ onClose }: { onClose: () => void }) {
  const [q, setQ] = useState("");
  const [active, setActive] = useState(0);
  const term = useDebounced(q.trim(), 180);
  const navigate = useNavigate();
  const { data: me } = useMe();
  const ref = useRef<HTMLDialogElement>(null);
  const devices = useQuery({
    queryKey: ["palette-devices", term],
    queryFn: () => api.devices({ search: term, limit: 6 }),
    enabled: term.length > 0,
    placeholderData: (prev) => prev,
  });

  useEffect(() => {
    const el = ref.current;
    if (el && !el.open) el.showModal?.();
  }, []);

  const needle = q.trim().toLowerCase();
  const screens = [...MAIN, ...ADMIN]
    .filter((it) => !it.admin || roleAllows(me?.role, "admin"))
    .filter((it) => !it.operator || roleAllows(me?.role, "operator"))
    .filter((it) => !needle || it.label.toLowerCase().includes(needle) || (it.keywords ?? "").includes(needle));
  const devs = needle ? (devices.data?.items ?? []) : [];
  const results = [
    ...devs.map((d) => ({ key: "d" + d.id, to: `/devices/${d.id}`, label: d.name, hint: [platformLabel(d.platform), d.model, ownerOf(d)].filter(Boolean).join(", "), icon: platformIcon(d.platform) })),
    ...screens.map((s) => ({ key: "s" + s.to, to: s.to, label: s.label, hint: "Screen", icon: s.icon })),
  ];
  const idx = Math.min(active, Math.max(results.length - 1, 0));

  const go = (to: string) => {
    onClose();
    navigate(to);
  };

  return (
    <dialog
      ref={ref}
      className="dialog palette"
      aria-label="Search"
      onCancel={(e) => {
        e.preventDefault();
        onClose();
      }}
      onClick={(e) => {
        if (e.target === ref.current) onClose();
      }}
    >
      <div className="palette__input">
        <Icon name="search" />
        <input
          type="text"
          role="combobox"
          aria-expanded="true"
          aria-controls="palette-list"
          aria-activedescendant={results[idx] ? "palette-" + results[idx].key : undefined}
          aria-label="Search devices and screens"
          placeholder="Device name, serial, owner, or a screen"
          autoFocus
          value={q}
          onChange={(e) => {
            setQ(e.target.value);
            setActive(0);
          }}
          onKeyDown={(e) => {
            if (e.key === "ArrowDown") {
              e.preventDefault();
              setActive((idx + 1) % Math.max(results.length, 1));
            } else if (e.key === "ArrowUp") {
              e.preventDefault();
              setActive((idx - 1 + results.length) % Math.max(results.length, 1));
            } else if (e.key === "Enter" && results[idx]) {
              e.preventDefault();
              go(results[idx].to);
            }
          }}
        />
        <kbd>Esc</kbd>
      </div>
      <ul className="palette__list" id="palette-list" role="listbox" aria-label="Results">
        {results.map((r, i) => (
          <li
            key={r.key}
            id={"palette-" + r.key}
            role="option"
            aria-selected={i === idx}
            className={cx("palette__item", i === idx && "palette__item--on")}
            onMouseEnter={() => setActive(i)}
            onClick={() => go(r.to)}
          >
            <Icon name={r.icon} />
            <span className="palette__label">{r.label}</span>
            <span className="palette__hint">{r.hint}</span>
          </li>
        ))}
        {results.length === 0 ? (
          <li className="palette__none" role="presentation">
            {devices.isFetching ? "Searching…" : `Nothing matches “${q.trim()}”. Try a device name, serial number or owner.`}
          </li>
        ) : null}
      </ul>
    </dialog>
  );
}

export function Shell() {
  const [drawer, setDrawer] = useState(false);
  const [palette, setPalette] = useState(false);
  const drawerRef = useRef<HTMLDialogElement>(null);
  const loc = useLocation();
  const mainRef = useRef<HTMLElement>(null);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setPalette((p) => !p);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  useEffect(() => {
    const el = drawerRef.current;
    if (!el) return;
    if (drawer && !el.open) el.showModal?.();
    if (!drawer && el.open) el.close?.();
  }, [drawer]);

  // After moving to another screen, start reading from its top.
  useEffect(() => {
    window.scrollTo(0, 0);
  }, [loc.pathname]);

  return (
    <div className="shell">
      <a className="skip" href="#main" onClick={() => mainRef.current?.focus()}>
        Skip to content
      </a>
      <aside className="shell__side">
        <Nav onSearch={() => setPalette(true)} />
      </aside>
      <header className="shell__bar">
        <IconButton icon="menu" label="Open menu" onClick={() => setDrawer(true)} />
        <NavLink to="/" className="shell__barbrand">
          <Logo size={26} />
          <span>Forest</span>
        </NavLink>
        <IconButton icon="search" label="Search" onClick={() => setPalette(true)} />
      </header>
      {drawer ? (
        <dialog
          ref={drawerRef}
          className="drawer"
          aria-label="Menu"
          onCancel={(e) => {
            e.preventDefault();
            setDrawer(false);
          }}
          onClick={(e) => {
            if (e.target === drawerRef.current) setDrawer(false);
          }}
        >
          <div className="drawer__close">
            <IconButton icon="x" label="Close menu" onClick={() => setDrawer(false)} />
          </div>
          <Nav
            onNavigate={() => setDrawer(false)}
            onSearch={() => {
              setDrawer(false);
              setPalette(true);
            }}
          />
        </dialog>
      ) : null}
      <main className="shell__main" id="main" tabIndex={-1} ref={mainRef}>
        <div className="shell__content">
          <Outlet />
        </div>
      </main>
      {palette ? <Palette onClose={() => setPalette(false)} /> : null}
    </div>
  );
}
