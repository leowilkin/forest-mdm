import { useId } from "react";
import type { InputHTMLAttributes, ReactNode, SelectHTMLAttributes, TextareaHTMLAttributes } from "react";
import { cx } from "./core";

interface FieldShell {
  label: ReactNode;
  help?: ReactNode;
  error?: string;
  optional?: boolean;
}

function useFieldIds(error?: string, help?: ReactNode) {
  const id = useId();
  const describedBy = [help ? id + "-help" : "", error ? id + "-err" : ""].filter(Boolean).join(" ") || undefined;
  return { id, describedBy };
}

function Shell({ id, label, help, error, optional, children, inline }: FieldShell & { id: string; children: ReactNode; inline?: boolean }) {
  return (
    <div className={cx("field", inline && "field--inline", error && "field--error")}>
      {inline ? children : null}
      <label htmlFor={id} className="field__label">
        {label}
        {optional ? <span className="field__opt"> (optional)</span> : null}
      </label>
      {inline ? null : children}
      {help ? (
        <p className="field__help" id={id + "-help"}>
          {help}
        </p>
      ) : null}
      {error ? (
        <p className="field__error" id={id + "-err"} role="alert">
          {error}
        </p>
      ) : null}
    </div>
  );
}

export function TextField({ label, help, error, optional, className, ...rest }: FieldShell & InputHTMLAttributes<HTMLInputElement>) {
  const { id, describedBy } = useFieldIds(error, help);
  return (
    <Shell id={id} label={label} help={help} error={error} optional={optional}>
      <input {...rest} id={id} className={cx("input", className)} aria-invalid={error ? true : undefined} aria-describedby={describedBy} />
    </Shell>
  );
}

export function TextArea({ label, help, error, optional, className, mono, ...rest }: FieldShell & TextareaHTMLAttributes<HTMLTextAreaElement> & { mono?: boolean }) {
  const { id, describedBy } = useFieldIds(error, help);
  return (
    <Shell id={id} label={label} help={help} error={error} optional={optional}>
      <textarea
        rows={4}
        {...rest}
        id={id}
        className={cx("input", "input--area", mono && "input--mono", className)}
        aria-invalid={error ? true : undefined}
        aria-describedby={describedBy}
        spellCheck={mono ? false : rest.spellCheck}
      />
    </Shell>
  );
}

export function SelectField({
  label,
  help,
  error,
  optional,
  className,
  options,
  ...rest
}: FieldShell & SelectHTMLAttributes<HTMLSelectElement> & { options: { value: string; label: string }[] }) {
  const { id, describedBy } = useFieldIds(error, help);
  return (
    <Shell id={id} label={label} help={help} error={error} optional={optional}>
      <select {...rest} id={id} className={cx("input", "input--select", className)} aria-invalid={error ? true : undefined} aria-describedby={describedBy}>
        {options.map((o) => (
          <option key={o.value} value={o.value}>
            {o.label}
          </option>
        ))}
      </select>
    </Shell>
  );
}

export function CheckField({ label, help, error, className, ...rest }: Omit<FieldShell, "optional"> & InputHTMLAttributes<HTMLInputElement>) {
  const { id, describedBy } = useFieldIds(error, help);
  return (
    <Shell id={id} label={label} help={help} error={error} inline>
      <input {...rest} type="checkbox" id={id} className={cx("check", className)} aria-invalid={error ? true : undefined} aria-describedby={describedBy} />
    </Shell>
  );
}

/** An on/off switch with a visible label. */
export function Switch({ checked, onChange, label, disabled, describedBy, hideLabel }: { checked: boolean; onChange: (v: boolean) => void; label: string; disabled?: boolean; describedBy?: string; hideLabel?: boolean }) {
  const id = useId();
  return (
    <span className="switch">
      <input
        id={id}
        type="checkbox"
        role="switch"
        className="switch__input"
        checked={checked}
        disabled={disabled}
        aria-describedby={describedBy}
        onChange={(e) => onChange(e.target.checked)}
      />
      <label htmlFor={id} className={hideLabel ? "sr-only" : "switch__label"}>
        {label}
      </label>
    </span>
  );
}

/** A small set of mutually exclusive choices, shown side by side (a radio group). */
export function Segmented<V extends string>({
  legend,
  value,
  onChange,
  options,
  hideLegend,
  disabled,
}: {
  legend: string;
  value: V;
  onChange: (v: V) => void;
  options: { value: V; label: string }[];
  hideLegend?: boolean;
  disabled?: boolean;
}) {
  const name = useId();
  return (
    <fieldset className="seg" disabled={disabled}>
      <legend className={hideLegend ? "sr-only" : "seg__legend"}>{legend}</legend>
      <div className="seg__opts">
        {options.map((o) => (
          <label key={o.value} className={cx("seg__opt", value === o.value && "seg__opt--on", `seg__opt--${o.value}`)}>
            <input type="radio" name={name} value={o.value} checked={value === o.value} onChange={() => onChange(o.value)} />
            <span>{o.label}</span>
          </label>
        ))}
      </div>
    </fieldset>
  );
}

/** Several checkboxes under one legend. */
export function CheckGroup<V extends string>({ legend, help, values, onChange, options }: { legend: string; help?: string; values: V[]; onChange: (v: V[]) => void; options: { value: V; label: string }[] }) {
  return (
    <fieldset className="checkgroup">
      <legend className="field__label">{legend}</legend>
      {help ? <p className="field__help">{help}</p> : null}
      <div className="checkgroup__opts">
        {options.map((o) => (
          <label key={o.value} className="chip-check">
            <input
              type="checkbox"
              checked={values.includes(o.value)}
              onChange={(e) => onChange(e.target.checked ? [...values, o.value] : values.filter((v) => v !== o.value))}
            />
            <span>{o.label}</span>
          </label>
        ))}
      </div>
    </fieldset>
  );
}
