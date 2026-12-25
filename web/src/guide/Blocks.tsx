// One renderer for every guide block. Channels describe their setup and their
// enrollment methods as data; nothing in here knows which channel it is drawing.
import { useState } from "react";
import { downloadFile, messageOf } from "../api/client";
import type { Block } from "../api/types";
import { Icon, Rings } from "../ui/Icon";
import { Button, CopyField, Note, Spinner, cx } from "../ui/core";
import { GuideForm } from "./GuideForm";
import { Markdown, isExternal, safeHref } from "./Markdown";
import { QRCode, qrMatrix } from "./QR";

export interface BlockContext {
  /** Reload whatever these blocks came from; called after a form succeeds. */
  onChanged?: () => void | Promise<unknown>;
  /** The step these blocks belong to is finished: wait blocks turn into a celebration. */
  stepDone?: boolean;
  /** Why forms cannot be submitted, when they cannot. */
  blocked?: string | null;
}

function DownloadBlock({ block }: { block: Block }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const url = safeHref(block.url ?? "");
  if (!url) return null;
  const go = () => {
    setBusy(true);
    setError(null);
    downloadFile(url, block.filename ?? "")
      .catch((e: unknown) => setError(messageOf(e)))
      .finally(() => setBusy(false));
  };
  return (
    <div className="gblock gblock--download">
      <Button icon="download" busy={busy} onClick={go}>
        {block.label || "Download"}
      </Button>
      {block.filename ? <span className="muted mono">{block.filename}</span> : null}
      {error ? <Note tone="danger">{error}</Note> : null}
    </div>
  );
}

function WaitBlock({ block, done }: { block: Block; done?: boolean }) {
  if (done) {
    return (
      <div className="gwait gwait--done" role="status">
        <span className="gwait__burst" aria-hidden="true">
          <Rings total={3} done={3} size={44} />
        </span>
        <div>
          <p className="gwait__title">Done</p>
          <p className="muted">{block.text || "That worked. You can move on."}</p>
        </div>
      </div>
    );
  }
  return (
    <div className="gwait" role="status" aria-live="polite">
      <Spinner size={20} />
      <div>
        <p className="gwait__title">{block.label || "Waiting"}…</p>
        <p className="muted">This page checks every few seconds. Leave it open.</p>
      </div>
    </div>
  );
}

function StatusBlock({ block }: { block: Block }) {
  const ok = block.ok;
  const state = ok === true ? "ok" : ok === false ? "bad" : "unknown";
  return (
    <div className={cx("gstatus", `gstatus--${state}`)}>
      <span className="gstatus__mark" aria-hidden="true">
        <Icon name={ok === true ? "check" : ok === false ? "x" : "help"} size={15} />
      </span>
      <div className="gstatus__body">
        <p className="gstatus__label">
          <span className="sr-only">{ok === true ? "OK: " : ok === false ? "Not yet: " : "Unknown: "}</span>
          {block.label}
        </p>
        {block.text ? <p className="gstatus__detail">{block.text}</p> : null}
      </div>
    </div>
  );
}

function QRBlock({ block }: { block: Block }) {
  const value = block.value ?? "";
  if (!value) return null;
  const fits = qrMatrix(value) !== null;
  return (
    <figure className="gqr">
      {fits ? (
        <QRCode value={value} label={block.label ? `QR code: ${block.label}` : "QR code"} />
      ) : (
        <Note tone="warning">This is too long for a QR code. Copy it instead.</Note>
      )}
      {block.label ? <figcaption>{block.label}</figcaption> : null}
      {block.text ? <p className="muted">{block.text}</p> : null}
      {!fits ? <CopyField value={value} /> : null}
    </figure>
  );
}

export function BlockView({ block, ctx }: { block: Block; ctx: BlockContext }) {
  switch (block.kind) {
    case "text":
      return block.text ? <Markdown text={block.text} /> : null;
    case "note": {
      const tone = block.tone === "warning" || block.tone === "success" || block.tone === "danger" ? block.tone : "info";
      return (
        <Note tone={tone} title={block.label}>
          <Markdown text={block.text ?? ""} />
        </Note>
      );
    }
    case "link": {
      const href = safeHref(block.url ?? "");
      if (!href) return null;
      const ext = isExternal(href);
      return (
        <div className="gblock">
          <a className="btn btn--secondary" href={href} target={ext ? "_blank" : undefined} rel={ext ? "noopener noreferrer" : undefined}>
            <span>{block.label || href}</span>
            {ext ? <Icon name="external" size={16} /> : null}
            {ext ? <span className="sr-only">(opens in a new tab)</span> : null}
          </a>
          {block.text ? <p className="muted">{block.text}</p> : null}
        </div>
      );
    }
    case "copy":
      return <CopyField label={block.label} value={block.value ?? ""} />;
    case "download":
      return <DownloadBlock block={block} />;
    case "qr":
      return <QRBlock block={block} />;
    case "form":
      return block.form ? <GuideForm form={block.form} onDone={ctx.onChanged} blocked={ctx.blocked} /> : null;
    case "status":
      return <StatusBlock block={block} />;
    case "wait":
      return <WaitBlock block={block} done={ctx.stepDone} />;
    default:
      // A kind this console does not know yet: show what it can rather than nothing.
      if (block.text) return <Markdown text={block.text} />;
      if (block.value) return <CopyField label={block.label} value={block.value} />;
      return null;
  }
}

export function Blocks({ blocks, ctx = {} }: { blocks: readonly Block[] | null | undefined; ctx?: BlockContext }) {
  if (!blocks || blocks.length === 0) return null;
  return (
    <div className="gblocks">
      {blocks.map((b, i) => (
        <BlockView key={`${b.kind}-${i}-${b.form ? JSON.stringify(b.form.fields?.map((f) => f.default ?? "")) : ""}`} block={b} ctx={ctx} />
      ))}
    </div>
  );
}

/** True when any block asks the console to keep polling. */
export function hasWait(blocks: readonly Block[] | null | undefined): boolean {
  return Boolean(blocks?.some((b) => b.kind === "wait"));
}
