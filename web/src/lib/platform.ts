import type { Platform } from "../api/types";
import type { IconName } from "../ui/Icon";

export const PLATFORMS: Platform[] = ["macos", "ios", "ipados", "tvos", "android", "windows", "linux"];

const LABELS: Record<string, string> = {
  macos: "macOS",
  ios: "iOS",
  ipados: "iPadOS",
  tvos: "tvOS",
  android: "Android",
  windows: "Windows",
  linux: "Linux",
};

const ICONS: Record<string, IconName> = {
  macos: "laptop",
  ios: "phone",
  ipados: "tablet",
  tvos: "tv",
  android: "phone",
  windows: "desktop",
  linux: "terminal",
};

export function platformLabel(p: string): string {
  return LABELS[p] ?? p;
}

export function platformIcon(p: string): IconName {
  return ICONS[p] ?? "device";
}

/** "macOS, Windows and Linux" */
export function platformList(ps: readonly string[]): string {
  const names = ps.map(platformLabel);
  if (names.length <= 1) return names.join("");
  return `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}`;
}

interface NavigatorLike {
  userAgent: string;
  platform?: string;
  maxTouchPoints?: number;
}

/** Best guess at the platform of the device the page is open on. Null when unsure. */
export function detectPlatform(nav: NavigatorLike): Platform | null {
  const ua = nav.userAgent;
  if (/Android/i.test(ua)) return "android";
  if (/AppleTV|tvOS/i.test(ua)) return "tvos";
  if (/iPhone|iPod/i.test(ua)) return "ios";
  if (/iPad/i.test(ua)) return "ipados";
  // iPadOS reports itself as a Mac; the touch screen gives it away.
  if (/Macintosh/i.test(ua)) return (nav.maxTouchPoints ?? 0) > 1 ? "ipados" : "macos";
  if (/Windows/i.test(ua)) return "windows";
  if (/Linux|X11|CrOS/i.test(ua)) return "linux";
  return null;
}
