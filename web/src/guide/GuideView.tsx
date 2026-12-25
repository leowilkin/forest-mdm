import { useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import type { Guide, Step } from "../api/types";
import { arr } from "../api/types";
import { Icon, Rings } from "../ui/Icon";
import { Badge, cx } from "../ui/core";
import { Blocks, hasWait } from "./Blocks";

export function guideProgress(guide: Guide): { done: number; total: number } {
  const required = arr(guide.steps).filter((s) => !s.optional);
  return { done: required.filter((s) => s.state === "done").length, total: required.length };
}

/** A guide has a wait block on a step that is not done yet: keep reloading it. */
export function guideIsWaiting(guide: Guide | undefined): boolean {
  return Boolean(guide && arr(guide.steps).some((s) => s.state !== "done" && hasWait(s.blocks)));
}

export const GUIDE_STATE: Record<string, { label: string; tone: "ok" | "info" | "muted" }> = {
  ready: { label: "Ready", tone: "ok" },
  in_progress: { label: "In progress", tone: "info" },
  not_started: { label: "Not set up", tone: "muted" },
};

function firstOpen(steps: Step[]): string | null {
  const next = steps.find((s) => s.state === "current" && !s.optional) ?? steps.find((s) => s.state === "current");
  return next?.id ?? null;
}

function stateWord(s: Step): string {
  if (s.state === "done") return "Done";
  if (s.optional) return "Optional";
  if (s.state === "current") return "Next";
  return "Later";
}

interface Props {
  guide: Guide;
  onChanged?: () => void | Promise<unknown>;
  blocked?: string | null;
  /** Extra console content shown inside a step, keyed by step id. */
  stepExtras?: Record<string, ReactNode>;
  headingLevel?: 2 | 3;
}

/**
 * The trail: a guide's steps in order, each a waypoint that is done, next or
 * still ahead. One step is open at a time; finishing it opens the next.
 */
export function GuideView({ guide, onChanged, blocked, stepExtras, headingLevel = 3 }: Props) {
  const steps = arr(guide.steps);
  const [open, setOpen] = useState<string | null>(() => firstOpen(steps));
  const prev = useRef<Record<string, string>>(Object.fromEntries(steps.map((s) => [s.id, s.state])));
  const [justDone, setJustDone] = useState<string | null>(null);

  useEffect(() => {
    const before = prev.current;
    const finished = steps.find((s) => s.state === "done" && before[s.id] !== undefined && before[s.id] !== "done");
    prev.current = Object.fromEntries(steps.map((s) => [s.id, s.state]));
    if (!finished) return;
    setJustDone(finished.id);
    // Steps that waited for something stay open to show that it happened;
    // the others hand over to the next step.
    if (finished.id === open && !hasWait(finished.blocks)) setOpen(firstOpen(steps));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [guide]);

  const H = `h${headingLevel}` as "h2" | "h3";

  return (
    <ol className="trail" aria-label={`Steps: ${guide.title}`}>
      {steps.map((s, i) => {
        const isOpen = open === s.id;
        const panelId = `step-${guide.id}-${s.id}`;
        return (
          <li key={s.id} className={cx("trail__step", `trail__step--${s.state}`, s.optional && "trail__step--optional", isOpen && "trail__step--open")}>
            <span className="trail__mark" aria-hidden="true">
              {s.state === "done" ? <Icon name="check" size={15} /> : <span className="trail__num">{i + 1}</span>}
            </span>
            <div className="trail__main">
              <H className="trail__heading">
                <button type="button" className="trail__toggle" aria-expanded={isOpen} aria-controls={panelId} onClick={() => setOpen(isOpen ? null : s.id)}>
                  <span className="trail__title">{s.title}</span>
                  <span className={cx("trail__state", `trail__state--${s.state}`)}>{stateWord(s)}</span>
                  <Icon name="chevronDown" size={16} className="trail__chev" />
                </button>
              </H>
              {isOpen ? (
                <div className="trail__panel" id={panelId}>
                  {justDone === s.id && !hasWait(s.blocks) ? (
                    <p className="trail__done" role="status">
                      <Icon name="check" size={16} /> This step is done.
                    </p>
                  ) : null}
                  <Blocks blocks={s.blocks} ctx={{ onChanged, stepDone: s.state === "done", blocked }} />
                  {stepExtras?.[s.id] ?? null}
                </div>
              ) : null}
            </div>
          </li>
        );
      })}
    </ol>
  );
}

/** Rings, a count and a state badge: how far along a guide is. */
export function GuideProgress({ guide, size = 44 }: { guide: Guide; size?: number }) {
  const { done, total } = guideProgress(guide);
  const st = GUIDE_STATE[guide.state] ?? GUIDE_STATE.not_started;
  return (
    <div className="gprogress">
      <Rings total={total} done={done} size={size} />
      <div>
        <p className="gprogress__count num">
          {done} of {total} {total === 1 ? "step" : "steps"} done
        </p>
        <Badge tone={st.tone}>{st.label}</Badge>
      </div>
    </div>
  );
}
