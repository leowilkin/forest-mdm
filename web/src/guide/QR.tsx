// QR codes are drawn here, in the browser, from the value alone.
import { useMemo } from "react";
import qrcode from "qrcode-generator";

export function qrMatrix(value: string): boolean[][] | null {
  try {
    const qr = qrcode(0, "M");
    qr.addData(value);
    qr.make();
    const n = qr.getModuleCount();
    return Array.from({ length: n }, (_, r) => Array.from({ length: n }, (_, c) => qr.isDark(r, c)));
  } catch {
    return null; // too much data for a QR code
  }
}

export function QRCode({ value, size = 220, label }: { value: string; size?: number; label: string }) {
  const matrix = useMemo(() => qrMatrix(value), [value]);
  if (!matrix) return null;
  const quiet = 4;
  const n = matrix.length + quiet * 2;
  let d = "";
  matrix.forEach((row, r) =>
    row.forEach((dark, c) => {
      if (dark) d += `M${c + quiet} ${r + quiet}h1v1h-1z`;
    }),
  );
  // Always dark on white: scanners need the contrast whatever the theme.
  return (
    <svg className="qr" width={size} height={size} viewBox={`0 0 ${n} ${n}`} role="img" aria-label={label} shapeRendering="crispEdges">
      <rect width={n} height={n} fill="#ffffff" />
      <path d={d} fill="#0b1410" />
    </svg>
  );
}
