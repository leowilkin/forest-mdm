// The markdown subset guides use: paragraphs, bold, inline code, links and
// lists. Parsed into React elements; nothing is ever injected as HTML.
import { Fragment } from "react";
import type { ReactNode } from "react";

type MdBlock = { kind: "p"; text: string } | { kind: "ul" | "ol"; items: string[] };

const UL = /^\s*[-*]\s+(.*)$/;
const OL = /^\s*\d+[.)]\s+(.*)$/;

export function parseBlocks(src: string): MdBlock[] {
  const out: MdBlock[] = [];
  let para: string[] = [];
  let list: { kind: "ul" | "ol"; items: string[] } | null = null;
  const flushPara = () => {
    if (para.length) out.push({ kind: "p", text: para.join(" ") });
    para = [];
  };
  const flushList = () => {
    if (list) out.push(list);
    list = null;
  };
  for (const raw of src.replace(/\r\n?/g, "\n").split("\n")) {
    const line = raw.trimEnd();
    const ul = UL.exec(line);
    const ol = ul ? null : OL.exec(line);
    if (ul || ol) {
      flushPara();
      const kind = ul ? "ul" : "ol";
      if (!list || list.kind !== kind) {
        flushList();
        list = { kind, items: [] };
      }
      list.items.push((ul ?? ol)![1]);
    } else if (line.trim() === "") {
      flushPara();
      flushList();
    } else if (list && /^\s+\S/.test(raw)) {
      // an indented continuation line belongs to the last list item
      list.items[list.items.length - 1] += " " + line.trim();
    } else {
      flushList();
      para.push(line.trim());
    }
  }
  flushPara();
  flushList();
  return out;
}

/** Only links that cannot run script are rendered as links. */
export function safeHref(href: string): string | null {
  const h = href.trim();
  if (/^(https?:|mailto:)/i.test(h)) return h;
  if (h.startsWith("/") && !h.startsWith("//")) return h;
  if (h.startsWith("#")) return h;
  return null;
}

export function isExternal(href: string): boolean {
  return /^https?:/i.test(href);
}

const INLINE = /(`[^`\n]+`)|(\*\*(?:[^*]|\*(?!\*))+\*\*)|(\[[^\]\n]+\]\([^)\s]+\))|(\*[^\s*](?:[^*\n]*[^\s*])?\*)/g;

export function renderInline(text: string, keyBase = "i"): ReactNode[] {
  const out: ReactNode[] = [];
  let last = 0;
  let n = 0;
  for (const m of text.matchAll(INLINE)) {
    const at = m.index ?? 0;
    if (at > last) out.push(text.slice(last, at));
    const tok = m[0];
    const key = `${keyBase}-${n++}`;
    if (m[1]) {
      out.push(<code key={key}>{tok.slice(1, -1)}</code>);
    } else if (m[2]) {
      out.push(<strong key={key}>{renderInline(tok.slice(2, -2), key)}</strong>);
    } else if (m[4]) {
      out.push(<em key={key}>{renderInline(tok.slice(1, -1), key)}</em>);
    } else {
      const close = tok.indexOf("](");
      const label = tok.slice(1, close);
      const href = safeHref(tok.slice(close + 2, -1));
      if (!href) {
        out.push(label);
      } else if (isExternal(href)) {
        out.push(
          <a key={key} href={href} target="_blank" rel="noopener noreferrer">
            {renderInline(label, key)}
            <span className="sr-only"> (opens in a new tab)</span>
          </a>,
        );
      } else {
        out.push(
          <a key={key} href={href}>
            {renderInline(label, key)}
          </a>,
        );
      }
    }
    last = at + tok.length;
  }
  if (last < text.length) out.push(text.slice(last));
  return out;
}

export function Markdown({ text }: { text: string }) {
  const blocks = parseBlocks(text);
  return (
    <div className="md">
      {blocks.map((b, i) => {
        if (b.kind === "p") return <p key={i}>{renderInline(b.text, `p${i}`)}</p>;
        const Tag = b.kind;
        return (
          <Tag key={i}>
            {b.items.map((it, j) => (
              <li key={j}>{renderInline(it, `l${i}-${j}`)}</li>
            ))}
          </Tag>
        );
      })}
    </div>
  );
}

/** One line of markdown, for places that cannot hold block elements. */
export function InlineMarkdown({ text }: { text: string }) {
  return <Fragment>{renderInline(text)}</Fragment>;
}
