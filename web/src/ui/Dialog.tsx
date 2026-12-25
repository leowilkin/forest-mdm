import { useEffect, useId, useRef, useState } from "react";
import type { FormEvent, ReactNode } from "react";
import { Button, Note, cx } from "./core";
import { IconButton } from "./core";
import { TextField } from "./form";
import { messageOf } from "../api/client";

interface DialogProps {
  open: boolean;
  onClose: () => void;
  title: string;
  children: ReactNode;
  footer?: ReactNode;
  size?: "sm" | "md" | "lg";
  /** Wraps body and footer in a form with this submit handler. */
  onSubmit?: (e: FormEvent<HTMLFormElement>) => void;
}

/** A modal on the native <dialog>: focus is trapped, Escape closes, the page behind is inert. */
export function Dialog({ open, onClose, title, children, footer, size = "md", onSubmit }: DialogProps) {
  const ref = useRef<HTMLDialogElement>(null);
  const titleId = useId();

  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    if (open && !el.open) {
      if (typeof el.showModal === "function") el.showModal();
      else el.setAttribute("open", "");
    } else if (!open && el.open) {
      if (typeof el.close === "function") el.close();
      else el.removeAttribute("open");
    }
  }, [open]);

  if (!open) return null;
  const body = (
    <>
      <div className="dialog__body">{children}</div>
      {footer ? <div className="dialog__foot">{footer}</div> : null}
    </>
  );
  return (
    <dialog
      ref={ref}
      className={cx("dialog", `dialog--${size}`)}
      aria-labelledby={titleId}
      onCancel={(e) => {
        e.preventDefault();
        onClose();
      }}
      onClick={(e) => {
        if (e.target === ref.current) onClose();
      }}
    >
      <div className="dialog__head">
        <h2 id={titleId}>{title}</h2>
        <IconButton icon="x" label="Close" onClick={onClose} />
      </div>
      {onSubmit ? (
        <form onSubmit={onSubmit} noValidate className="dialog__form">
          {body}
        </form>
      ) : (
        body
      )}
    </dialog>
  );
}

interface ConfirmProps {
  open: boolean;
  onClose: () => void;
  title: string;
  /** What will happen, in a sentence or two. Name the thing being acted on. */
  children: ReactNode;
  confirmLabel: string;
  /** Runs the action. The dialog shows the error if it throws and closes if it resolves. */
  onConfirm: () => Promise<unknown>;
  danger?: boolean;
  /** Ask the person to type this exact text first (used for wipe). */
  typeToConfirm?: string;
  typeLabel?: string;
}

export function ConfirmDialog({ open, onClose, title, children, confirmLabel, onConfirm, danger, typeToConfirm, typeLabel }: ConfirmProps) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [typed, setTyped] = useState("");

  useEffect(() => {
    if (open) {
      setError(null);
      setTyped("");
      setBusy(false);
    }
  }, [open]);

  const matches = !typeToConfirm || typed.trim() === typeToConfirm.trim();

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!matches || busy) return;
    setBusy(true);
    setError(null);
    onConfirm().then(
      () => {
        setBusy(false);
        onClose();
      },
      (err: unknown) => {
        setBusy(false);
        setError(messageOf(err));
      },
    );
  };

  return (
    <Dialog
      open={open}
      onClose={onClose}
      title={title}
      size="sm"
      onSubmit={submit}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant={danger ? "danger" : "primary"} busy={busy} blocked={matches ? null : `Type ${typeToConfirm} to continue`}>
            {confirmLabel}
          </Button>
        </>
      }
    >
      <div className="confirm__text">{children}</div>
      {typeToConfirm ? (
        <TextField
          label={typeLabel ?? `Type ${typeToConfirm} to confirm`}
          value={typed}
          onChange={(e) => setTyped(e.target.value)}
          autoComplete="off"
          autoCapitalize="off"
          spellCheck={false}
          autoFocus
        />
      ) : null}
      {error ? <Note tone="danger">{error}</Note> : null}
    </Dialog>
  );
}
