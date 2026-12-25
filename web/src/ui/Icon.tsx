// A small hand-drawn icon set (20×20, 1.6 stroke). Kept inline so the console
// never fetches an icon from anywhere.
import type { ReactNode } from "react";

const paths = {
  home: <path d="M3.5 9.2 10 3.8l6.5 5.4V16a.8.8 0 0 1-.8.8h-3.5v-4.6H7.8v4.6H4.3a.8.8 0 0 1-.8-.8Z" />,
  device: <><rect x="3" y="4" width="14" height="9.5" rx="1.4" /><path d="M7 16.5h6M10 13.5v3" /></>,
  desktop: <><rect x="3" y="4" width="14" height="9.5" rx="1.4" /><path d="M7 16.5h6M10 13.5v3" /></>,
  laptop: <><path d="M4.5 5.6c0-.6.5-1.1 1.1-1.1h8.8c.6 0 1.1.5 1.1 1.1V12h-11Z" /><path d="M2.5 14.6h15l-.9 1.4H3.4Z" /></>,
  phone: <><rect x="6" y="2.8" width="8" height="14.4" rx="1.8" /><path d="M9 14.6h2" /></>,
  tablet: <><rect x="4.2" y="2.8" width="11.6" height="14.4" rx="1.8" /><path d="M9 14.6h2" /></>,
  tv: <><rect x="2.8" y="4.2" width="14.4" height="9.6" rx="1.4" /><path d="M6.5 16.6h7" /></>,
  terminal: <><rect x="2.8" y="4" width="14.4" height="12" rx="1.6" /><path d="m6 8 2.4 2L6 12M10.4 12.2H14" /></>,
  group: <><circle cx="7.2" cy="7.4" r="2.6" /><path d="M2.6 16c.4-2.6 2.2-4 4.6-4s4.2 1.4 4.6 4" /><path d="M12.6 5a2.6 2.6 0 0 1 0 4.9M14.4 12.2c1.6.5 2.7 1.8 3 3.8" /></>,
  shield: <><path d="M10 2.8 4 5v4.6c0 3.6 2.4 6.3 6 7.6 3.6-1.3 6-4 6-7.6V5Z" /><path d="m7.4 9.9 1.9 1.9 3.4-3.7" /></>,
  link: <><path d="M8.4 11.6a3.2 3.2 0 0 0 4.5 0l2.6-2.6a3.2 3.2 0 0 0-4.5-4.5l-1 1" /><path d="M11.6 8.4a3.2 3.2 0 0 0-4.5 0L4.5 11a3.2 3.2 0 0 0 4.5 4.5l1-1" /></>,
  unlink: <><path d="m11 5.5 1-1a3.2 3.2 0 0 1 4.5 4.5l-1 1M9 14.5l-1 1A3.2 3.2 0 0 1 3.5 11l1-1" /><path d="M7 3v2M3 7h2M13 17v-2M17 13h-2" /></>,
  code: <path d="m7 6.5-3.5 3.5L7 13.5M13 6.5l3.5 3.5-3.5 3.5M11.2 4.5 8.8 15.5" />,
  box: <><path d="M10 2.8 16.5 6v8L10 17.2 3.5 14V6Z" /><path d="M3.5 6 10 9.2 16.5 6M10 9.2v8" /></>,
  list: <path d="M7 5.5h9.5M7 10h9.5M7 14.5h9.5M3.5 5.5h.01M3.5 10h.01M3.5 14.5h.01" />,
  clock: <><circle cx="10" cy="10" r="7" /><path d="M10 6v4.2l2.8 1.8" /></>,
  settings: <><circle cx="10" cy="10" r="2.6" /><path d="M10 2.6v2M10 15.4v2M2.6 10h2M15.4 10h2M4.8 4.8l1.4 1.4M13.8 13.8l1.4 1.4M4.8 15.2l1.4-1.4M13.8 6.2l1.4-1.4" /></>,
  trail: <><circle cx="5" cy="15" r="1.9" /><circle cx="15" cy="5" r="1.9" /><path d="M6.9 15H11a2.5 2.5 0 0 0 0-5H9a2.5 2.5 0 0 1 0-5h4.1" /></>,
  search: <><circle cx="9" cy="9" r="5.4" /><path d="m13.2 13.2 3.6 3.6" /></>,
  check: <path d="m4.5 10.4 3.6 3.6 7.4-8" />,
  x: <path d="m5 5 10 10M15 5 5 15" />,
  plus: <path d="M10 4v12M4 10h12" />,
  minus: <path d="M4 10h12" />,
  chevronRight: <path d="m7.5 4.5 5.5 5.5-5.5 5.5" />,
  chevronDown: <path d="m4.5 7.5 5.5 5.5 5.5-5.5" />,
  chevronLeft: <path d="M12.5 4.5 7 10l5.5 5.5" />,
  arrowUp: <path d="M10 16V4.5M5 9l5-5 5 5" />,
  arrowDown: <path d="M10 4v11.5M5 11l5 5 5-5" />,
  external: <path d="M11.5 3.5h5v5M16.2 3.8 9.5 10.5M14 11.5v4a1 1 0 0 1-1 1H4.5a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h4" />,
  copy: <><rect x="7" y="7" width="9.5" height="9.5" rx="1.6" /><path d="M13 7V5a1.5 1.5 0 0 0-1.5-1.5H5A1.5 1.5 0 0 0 3.500 5v6.500A1.500 1.500 0 0 0 5 13h2" /></>,
  download: <path d="M10 3.5v9M6 9l4 4 4-4M4 16.5h12" />,
  upload: <path d="M10 13V4M6 7.5l4-4 4 4M4 16.5h12" />,
  qr: <><rect x="3.5" y="3.5" width="5" height="5" rx=".8" /><rect x="11.5" y="3.5" width="5" height="5" rx=".8" /><rect x="3.5" y="11.5" width="5" height="5" rx=".8" /><path d="M11.5 11.5h2v2M16.5 11.500v.01M11.500 16.500h.01M14 16.500h2.500V14" /></>,
  refresh: <><path d="M16 10a6 6 0 0 1-10.6 3.9M4 10a6 6 0 0 1 10.600-3.900" /><path d="M14.800 3v3.300h-3.300M5.200 17v-3.300h3.300" /></>,
  lock: <><rect x="4.500" y="9" width="11" height="7.500" rx="1.500" /><path d="M7 9V6.500a3 3 0 0 1 6 0V9" /></>,
  power: <><path d="M10 3v6.500" /><path d="M6.200 5.800a6 6 0 1 0 7.600 0" /></>,
  message: <path d="M4 4.500h12a1 1 0 0 1 1 1v8a1 1 0 0 1-1 1H9.500L6 17.500v-3H4a1 1 0 0 1-1-1v-8a1 1 0 0 1 1-1Z" />,
  pin: <><path d="M10 17.500s5.500-4.800 5.500-9a5.500 5.500 0 0 0-11 0c0 4.200 5.500 9 5.500 9Z" /><circle cx="10" cy="8.500" r="2" /></>,
  key: <><circle cx="6.800" cy="13.200" r="3.300" /><path d="m9.200 10.800 7-7M13.500 6.500l2 2M11.500 8.500l1.500 1.500" /></>,
  trash: <path d="M3.500 5.500h13M8 5.500V4a.8.8 0 0 1 .8-.8h2.400a.8.8 0 0 1 .8.800v1.500M5.500 5.500l.7 10.200a1 1 0 0 0 1 .9h5.600a1 1 0 0 0 1-.900l.700-10.200M8.500 8.500v5M11.500 8.500v5" />,
  edit: <path d="M12.800 4.200 15.800 7.200 7.500 15.500l-3.800.800.800-3.800ZM11.500 5.500l3 3" />,
  more: <path d="M4.500 10h.01M10 10h.01M15.500 10h.01" strokeWidth="2.600" />,
  menu: <path d="M3.500 6h13M3.500 10h13M3.500 14h13" />,
  sun: <><circle cx="10" cy="10" r="3.200" /><path d="M10 2.500v1.800M10 15.700v1.800M2.500 10h1.800M15.700 10h1.800M4.700 4.700 6 6M14 14l1.300 1.300M4.700 15.300 6 14M14 6l1.300-1.300" /></>,
  moon: <path d="M16.500 11.600A6.800 6.800 0 0 1 8.400 3.500a6.800 6.800 0 1 0 8.100 8.100Z" />,
  auto: <><circle cx="10" cy="10" r="7" /><path d="M10 3v14a7 7 0 0 0 0-14Z" fill="currentColor" stroke="none" /></>,
  info: <><circle cx="10" cy="10" r="7" /><path d="M10 9v4.500M10 6.500h.01" /></>,
  warning: <><path d="M10 3.200 17.500 16h-15Z" /><path d="M10 8v3.800M10 13.800h.01" /></>,
  help: <><circle cx="10" cy="10" r="7" /><path d="M7.800 8a2.300 2.300 0 1 1 3.300 2.100c-.700.400-1.100.900-1.100 1.700M10 14.200h.01" /></>,
  user: <><circle cx="10" cy="7" r="3.200" /><path d="M3.800 17c.600-3.200 3-5 6.200-5s5.600 1.800 6.200 5" /></>,
  signout: <path d="M8 3.500H5a1 1 0 0 0-1 1v11a1 1 0 0 0 1 1h3M12.500 6.500 16 10l-3.500 3.500M16 10H8" />,
  spark: <path d="M10 2.800 11.600 8.400 17.200 10l-5.600 1.600L10 17.200 8.400 11.600 2.800 10l5.600-1.600Z" />,
  filter: <path d="M3.500 5h13l-5 6v4.500l-3 1.500v-6Z" />,
  file: <><path d="M5.500 2.800h6l3.500 3.500v10a1 1 0 0 1-1 1h-8.500a1 1 0 0 1-1-1v-12.500a1 1 0 0 1 1-1Z" /><path d="M11.500 2.800v3.500H15" /></>,
  wifi: <path d="M3 8.200a10.500 10.500 0 0 1 14 0M5.500 10.800a6.800 6.800 0 0 1 9 0M8 13.300a3.200 3.200 0 0 1 4 0M10 16h.01" />,
  eye: <><path d="M2.500 10s2.800-5 7.500-5 7.500 5 7.500 5-2.800 5-7.500 5-7.500-5-7.500-5Z" /><circle cx="10" cy="10" r="2.200" /></>,
} satisfies Record<string, ReactNode>;

export type IconName = keyof typeof paths;

export function Icon({ name, size = 18, className }: { name: IconName; size?: number; className?: string }) {
  return (
    <svg
      className={"icon" + (className ? " " + className : "")}
      width={size}
      height={size}
      viewBox="0 0 20 20"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.6"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      focusable="false"
    >
      {paths[name]}
    </svg>
  );
}

/**
 * Growth rings: Forest's progress mark. One ring per step, drawn from the
 * centre out; finished steps are solid. It reads as a tree's cross-section.
 */
export function Rings({ total, done, size = 40, label }: { total: number; done: number; size?: number; label?: string }) {
  const n = Math.max(1, Math.min(total, 7));
  const filled = total > 7 ? Math.round((done / total) * n) : Math.min(done, n);
  const max = 17;
  const min = n === 1 ? 9 : 3.4;
  const gap = n === 1 ? 0 : (max - min) / (n - 1);
  const w = Math.max(1.6, Math.min(3.4, gap * 0.56 || 3.4));
  return (
    <svg
      className={"rings" + (filled >= n ? " rings--full" : "")}
      width={size}
      height={size}
      viewBox="0 0 40 40"
      role={label ? "img" : undefined}
      aria-label={label}
      aria-hidden={label ? undefined : true}
    >
      {Array.from({ length: n }, (_, i) => (
        <circle
          key={i}
          cx="20"
          cy="20"
          r={min + gap * i}
          fill="none"
          strokeWidth={w}
          className={i < filled ? "rings__on" : "rings__off"}
        />
      ))}
    </svg>
  );
}

export function Logo({ size = 28 }: { size?: number }) {
  return (
    <svg className="logo" width={size} height={size} viewBox="0 0 64 64" aria-hidden="true">
      <rect width="64" height="64" rx="15" className="logo__bg" />
      <g fill="none" strokeLinecap="round" className="logo__fg">
        <circle cx="32" cy="32" r="5" strokeWidth="5" />
        <path d="M32 18a14 14 0 1 1-12.100 7" strokeWidth="4.500" />
        <path d="M51.600 40.600A21.500 21.500 0 1 1 43 13.500" strokeWidth="4.500" />
      </g>
    </svg>
  );
}
