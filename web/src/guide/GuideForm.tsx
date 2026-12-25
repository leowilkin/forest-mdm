import { useState } from "react";
import type { FormEvent } from "react";
import { ApiError, fieldsOf, messageOf, request } from "../api/client";
import type { Field, GuideForm as FormDef } from "../api/types";
import { arr } from "../api/types";
import { Button, Note } from "../ui/core";
import { CheckField, SelectField, TextArea, TextField } from "../ui/form";
import { InlineMarkdown } from "./Markdown";

type Value = string | boolean | File | null;

function initial(f: Field): Value {
  if (f.type === "checkbox") return f.default === "true" || f.default === "1" || f.default === "on";
  if (f.type === "file") return null;
  if (f.type === "select") return f.default ?? arr(f.options)[0]?.value ?? "";
  return f.default ?? "";
}

function toBase64(buf: ArrayBuffer): string {
  const bytes = new Uint8Array(buf);
  let bin = "";
  for (let i = 0; i < bytes.length; i += 0x8000) {
    bin += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  }
  return btoa(bin);
}

// Read through FileReader: it works everywhere a file input does.
function readFile(file: File, encoding: string | undefined): Promise<string> {
  return new Promise((resolve, reject) => {
    const r = new FileReader();
    r.onerror = () => reject(new Error(`Could not read ${file.name}. Choose the file again.`));
    r.onload = () => resolve(encoding === "base64" ? toBase64(r.result as ArrayBuffer) : (r.result as string));
    if (encoding === "base64") r.readAsArrayBuffer(file);
    else r.readAsText(file);
  });
}

/** Builds the JSON body an operation expects from what the person entered. */
export async function buildBody(fields: Field[], values: Record<string, Value>): Promise<Record<string, unknown>> {
  const body: Record<string, unknown> = {};
  for (const f of fields) {
    const v = values[f.name];
    switch (f.type) {
      case "checkbox":
        body[f.name] = v === true;
        break;
      case "number":
        if (typeof v === "string" && v.trim() !== "") body[f.name] = Number(v);
        break;
      case "file":
        if (v instanceof File) body[f.name] = await readFile(v, f.encoding);
        break;
      default:
        // An untouched optional field is left out; a cleared one is sent so it can be emptied.
        if (typeof v === "string" && (v !== "" || f.required || (f.default ?? "") !== "")) body[f.name] = v;
    }
  }
  return body;
}

export function validate(fields: Field[], values: Record<string, Value>): Record<string, string> {
  const errs: Record<string, string> = {};
  for (const f of fields) {
    const v = values[f.name];
    if (f.required) {
      if (f.type === "file" && !(v instanceof File)) errs[f.name] = "Choose a file.";
      else if (f.type !== "file" && f.type !== "checkbox" && (typeof v !== "string" || v.trim() === "")) errs[f.name] = "Fill this in.";
    }
    if (f.type === "number" && typeof v === "string" && v.trim() !== "" && Number.isNaN(Number(v))) errs[f.name] = "Enter a number.";
  }
  return errs;
}

interface Props {
  form: FormDef;
  /** Called after the operation succeeded, so the guide can be reloaded. */
  onDone?: () => void | Promise<unknown>;
  /** Why the form cannot be submitted (usually the person's role). */
  blocked?: string | null;
}

export function GuideForm({ form, onDone, blocked }: Props) {
  const fields = arr(form.fields);
  const [values, setValues] = useState<Record<string, Value>>(() => Object.fromEntries(fields.map((f) => [f.name, initial(f)])));
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [formError, setFormError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [saved, setSaved] = useState(false);

  const set = (name: string, v: Value) => {
    setValues((cur) => ({ ...cur, [name]: v }));
    setSaved(false);
    if (errors[name]) setErrors((cur) => ({ ...cur, [name]: "" }));
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (busy || blocked) return;
    const local = validate(fields, values);
    setErrors(local);
    setFormError(null);
    if (Object.keys(local).length > 0) return;
    setBusy(true);
    try {
      const body = await buildBody(fields, values);
      await request(form.method || "POST", form.path, { body });
      setSaved(true);
      await onDone?.();
    } catch (err) {
      const fieldErrs = fieldsOf(err);
      const known = Object.fromEntries(Object.entries(fieldErrs).filter(([k]) => fields.some((f) => f.name === k)));
      setErrors(known);
      // If every problem is shown next to its field, the summary would only repeat it.
      const allPlaced = err instanceof ApiError && Object.keys(fieldErrs).length > 0 && Object.keys(known).length === Object.keys(fieldErrs).length;
      setFormError(allPlaced ? null : messageOf(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <form className="gform" onSubmit={submit} noValidate>
      {fields.map((f) => {
        const common = {
          label: f.label,
          help: f.help ? <InlineMarkdown text={f.help} /> : undefined,
          error: errors[f.name] || undefined,
          name: f.name,
          required: f.required,
        };
        const v = values[f.name];
        switch (f.type) {
          case "textarea":
            return <TextArea key={f.name} {...common} optional={!f.required} placeholder={f.placeholder} value={v as string} onChange={(e) => set(f.name, e.target.value)} />;
          case "checkbox":
            return <CheckField key={f.name} {...common} checked={v === true} onChange={(e) => set(f.name, e.target.checked)} />;
          case "select":
            return <SelectField key={f.name} {...common} optional={!f.required} options={arr(f.options)} value={v as string} onChange={(e) => set(f.name, e.target.value)} />;
          case "file":
            return (
              <TextField
                key={f.name}
                {...common}
                optional={!f.required}
                type="file"
                accept={f.accept}
                onChange={(e) => set(f.name, e.target.files?.[0] ?? null)}
              />
            );
          default: {
            const type = ["password", "email", "url", "number"].includes(f.type) ? f.type : "text";
            return (
              <TextField
                key={f.name}
                {...common}
                optional={!f.required}
                type={type}
                inputMode={type === "number" ? "decimal" : undefined}
                placeholder={f.placeholder}
                value={v as string}
                autoComplete={type === "password" ? "new-password" : "off"}
                autoCapitalize={type === "text" ? undefined : "off"}
                spellCheck={type === "text" ? undefined : false}
                onChange={(e) => set(f.name, e.target.value)}
              />
            );
          }
        }
      })}
      {formError ? <Note tone="danger">{formError}</Note> : null}
      <div className="formactions">
        <Button type="submit" variant="primary" busy={busy} blocked={blocked}>
          {form.submit || "Save"}
        </Button>
        {saved && !busy ? (
          <span className="gform__saved" role="status">
            Saved
          </span>
        ) : null}
      </div>
    </form>
  );
}
