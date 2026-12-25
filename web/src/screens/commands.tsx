// Sending commands and reading their results. Used by the device page, the
// bulk actions on the device list and the fleet-wide history.
import { useEffect, useState } from "react";
import type { FormEvent } from "react";
import { Link } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { messageOf } from "../api/client";
import { api } from "../api/endpoints";
import type { BulkResult, Command, Device } from "../api/types";
import { arr } from "../api/types";
import { COMMANDS, COMMAND_STATUS, channelLabel, commandLabel } from "../lib/labels";
import { formatDateTime, plural, relativeTime } from "../lib/format";
import { roleAllows, useCan, useRole } from "../session";
import { ConfirmDialog, Dialog } from "../ui/Dialog";
import { Icon } from "../ui/Icon";
import { Badge, Button, CopyField, Note, RawDisclosure, cx } from "../ui/core";
import { Segmented, SelectField, TextArea, TextField } from "../ui/form";
import { useToast } from "../ui/Toast";
import { DeviceRef, asRecord } from "./shared";

/** Commands that run code, pass native payloads through, erase or release a device are for administrators. */
export const ADMIN_COMMANDS = new Set(["run_script", "raw", "install_app", "wipe", "unenroll"]);
/** Commands the API refuses to send to several devices at once. */
export const SINGLE_ONLY = new Set(["wipe", "unenroll"]);

export function commandRole(type: string): "admin" | "operator" {
  return ADMIN_COMMANDS.has(type) ? "admin" : "operator";
}

const INTERPRETERS = [
  { value: "", label: "Default for the platform" },
  { value: "sh", label: "sh" },
  { value: "bash", label: "bash" },
  { value: "zsh", label: "zsh" },
  { value: "powershell", label: "PowerShell" },
  { value: "python", label: "Python" },
];

interface Target {
  /** One device (sent with devices.command) or several (commands.bulk). */
  devices: (Pick<Device, "id" | "name"> & Partial<Pick<Device, "platform" | "facts">>)[];
}

function targetText(devices: Target["devices"]): string {
  return devices.length === 1 ? devices[0].name : plural(devices.length, "device");
}

function useSend(devices: Target["devices"], onSent: (r: BulkResult | Command) => void) {
  const qc = useQueryClient();
  return async (type: string, payload?: unknown): Promise<BulkResult | Command> => {
    const res =
      devices.length === 1
        ? await api.sendCommand(devices[0].id, { type, payload })
        : await api.bulkCommand({ type, payload, device_ids: devices.map((d) => d.id) });
    await qc.invalidateQueries({ queryKey: ["commands"] });
    onSent(res);
    return res;
  };
}

function SkippedList({ result, devices }: { result: BulkResult; devices: Target["devices"] }) {
  const skipped = Object.entries(result.skipped ?? {});
  if (skipped.length === 0) return null;
  const names = new Map(devices.map((d) => [d.id, d.name]));
  return (
    <Note tone="warning" title={`Sent to ${plural(arr(result.queued).length, "device")}; ${skipped.length} skipped`}>
      <ul className="bullets">
        {skipped.map(([id, why]) => (
          <li key={id}>
            <strong>{names.get(id) ?? "A device"}</strong>: {why}
          </li>
        ))}
      </ul>
    </Note>
  );
}

/**
 * The dialog for one command type: a confirmation for simple commands, a small
 * form for those with options, and typing the device name for wipe.
 */
export function CommandDialog({ type, devices, onClose }: { type: string | null; devices: Target["devices"]; onClose: () => void }) {
  const toast = useToast();
  const role = useRole();
  const isAdmin = roleAllows(role, "admin");
  const [result, setResult] = useState<BulkResult | null>(null);
  /** A passcode the admin just set. The server never shows it again, so it is shown once from what was typed. */
  const [reveal, setReveal] = useState<string | null>(null);
  /** What the server did with a passcode command sent to several devices: some may have been skipped. */
  const [revealResult, setRevealResult] = useState<BulkResult | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [fields, setFields] = useState<Record<string, string>>({});
  const [scriptMode, setScriptMode] = useState<"saved" | "write">("saved");
  const scripts = useQuery({ queryKey: ["scripts"], queryFn: api.scripts, enabled: type === "run_script" });
  const qc = useQueryClient();

  useEffect(() => {
    setResult(null);
    setReveal(null);
    setRevealResult(null);
    setError(null);
    setBusy(false);
    setFields({});
    setScriptMode("saved");
  }, [type]);

  const info = type ? COMMANDS[type] : undefined;
  const label = type ? commandLabel(type) : "";
  const who = targetText(devices);

  const done = (r: BulkResult | Command) => {
    const skipped = "skipped" in r ? Object.keys(r.skipped ?? {}).length : 0;
    if (skipped > 0) {
      setResult(r as BulkResult);
      return;
    }
    toast.ok(devices.length === 1 ? `${label}: sent to ${who}` : `${label}: sent to ${who}`);
    onClose();
  };
  const send = useSend(devices, done);
  const sendQuiet = useSend(devices, () => undefined);

  if (!type) return null;

  if (result) {
    return (
      <Dialog open onClose={onClose} title={label} size="sm" footer={<Button variant="primary" onClick={onClose}>Done</Button>}>
        <SkippedList result={result} devices={devices} />
      </Dialog>
    );
  }

  if (reveal !== null) {
    return (
      <Dialog
        open
        onClose={onClose}
        title={`New passcode for ${revealResult ? plural(arr(revealResult.queued).length, "device") : who}`}
        size="sm"
        footer={<Button variant="primary" onClick={onClose}>I have noted it</Button>}
      >
        {revealResult ? <SkippedList result={revealResult} devices={devices} /> : null}
        <p>{revealResult ? "The command is on its way to the devices that were not skipped. Once a device has it, this passcode unlocks it:" : "The command is on its way. Once the device has it, this passcode unlocks it:"}</p>
        <CopyField label="New passcode" value={reveal} />
        <Note tone="warning">
          <p>Write it down or pass it on now. Forest does not show it again, not even to you.</p>
        </Note>
      </Dialog>
    );
  }

  const f = (k: string) => fields[k] ?? "";
  const set = (k: string) => (e: { target: { value: string } }) => setFields((cur) => ({ ...cur, [k]: e.target.value }));

  // ---- simple commands: say what will happen, then send ----
  if (!info?.form) {
    const wipe = type === "wipe";
    const one = devices.length === 1 ? devices[0] : undefined;
    // A fully managed Android device can only leave management by being erased.
    const erases = type === "unenroll" && one?.platform === "android" && one.facts?.supervised === true;
    const profile = one?.platform === "android" && one.facts?.supervised === false;
    return (
      <ConfirmDialog
        open
        onClose={onClose}
        title={`${label} ${devices.length === 1 ? devices[0].name : who}?`}
        confirmLabel={wipe ? (profile ? "Remove the work profile" : "Wipe this device") : erases ? "Unenroll and erase" : type === "unenroll" ? "Unenroll" : label}
        danger={info?.danger}
        typeToConfirm={wipe || erases ? devices[0]?.name : undefined}
        typeLabel={wipe || erases ? `Type the device name (${devices[0]?.name}) to confirm` : undefined}
        onConfirm={() => send(type, erases ? { erase: true } : undefined)}
      >
        <p>{info?.description ?? `Sends the ${type} command.`}</p>
        {wipe && profile ? (
          <Note tone="danger">
            <p>
              <strong>{devices[0]?.name}</strong> is a personal device with a work profile. The work profile and everything in it will be removed. Personal apps and data are not touched; Forest cannot erase the whole phone. This cannot be
              undone.
            </p>
          </Note>
        ) : wipe ? (
          <Note tone="danger">
            <p>
              Everything on <strong>{devices[0]?.name}</strong> will be erased. This cannot be undone or canceled once the device receives it.
            </p>
          </Note>
        ) : null}
        {erases ? (
          <Note tone="danger">
            <p>
              <strong>{devices[0]?.name}</strong> is a fully managed Android device. It can only leave management by being erased, so unenrolling it factory-resets it. This cannot be undone.
            </p>
          </Note>
        ) : type === "unenroll" ? (
          <p>
            <strong>{devices[0]?.name}</strong> will stop being managed: policies are removed and it no longer accepts commands. To manage it again it has to be enrolled again.
          </p>
        ) : null}
        <p className="muted">The command is delivered the next time the device checks in.</p>
      </ConfirmDialog>
    );
  }

  // ---- commands with options ----
  let body: React.ReactNode = null;
  let build: () => { payload?: unknown; scriptId?: string; reveal?: string } | string = () => ({});

  if (type === "message") {
    body = <TextArea label="Message" value={f("text")} onChange={set("text")} rows={3} autoFocus help="Shown on the screen of the device." />;
    build = () => (f("text").trim() ? { payload: { text: f("text").trim() } } : "Write the message to show.");
  } else if (type === "clear_passcode") {
    const canSet = devices.every((d) => d.platform === "android");
    body = !canSet ? (
      <p>The passcode is removed and the person chooses a new one the next time they use the device.</p>
    ) : (
      <TextField
        label="New passcode"
        optional
        value={f("new_passcode")}
        onChange={set("new_passcode")}
        autoComplete="off"
        className="input--mono"
        help="Leave empty to remove the passcode. If you set one, Forest shows it to you once after sending and never again."
      />
    );
    build = () => (f("new_passcode") ? { payload: { new_passcode: f("new_passcode") }, reveal: f("new_passcode") } : {});
  } else if (type === "lost_mode_on") {
    body = (
      <>
        <TextArea label="Message on the lock screen" value={f("message")} onChange={set("message")} rows={2} autoFocus />
        <TextField label="Phone number to call" optional type="tel" value={f("phone")} onChange={set("phone")} />
        <TextField label="Footnote" optional value={f("footnote")} onChange={set("footnote")} />
      </>
    );
    build = () => {
      if (!f("message").trim()) return "Write the message to show on the lock screen.";
      const p: Record<string, string> = { message: f("message").trim() };
      if (f("phone").trim()) p.phone = f("phone").trim();
      if (f("footnote").trim()) p.footnote = f("footnote").trim();
      return { payload: p };
    };
  } else if (type === "install_app") {
    body = (
      <>
        <TextField label="App identifier" value={f("id")} onChange={set("id")} autoFocus className="input--mono" help="Bundle identifier, package name, or winget or package id, depending on the platform." />
        <TextField label="Name" optional value={f("name")} onChange={set("name")} />
        <TextField label="Installer address" optional type="url" value={f("url")} onChange={set("url")} help="A pkg, msi, apk, deb or rpm the device downloads." />
      </>
    );
    build = () => {
      if (!f("id").trim()) return "Enter the app identifier.";
      const p: Record<string, string> = { id: f("id").trim() };
      if (f("name").trim()) p.name = f("name").trim();
      if (f("url").trim()) p.url = f("url").trim();
      return { payload: p };
    };
  } else if (type === "raw") {
    body = (
      <>
        <Note tone="warning">
          <p>A native command is passed to the device's channel untouched. Use it only when no built-in command does what you need.</p>
        </Note>
        <TextArea label="Command (JSON)" mono rows={8} value={f("raw")} onChange={set("raw")} autoFocus help="The channel's own command format, as JSON." />
      </>
    );
    build = () => {
      try {
        return { payload: JSON.parse(f("raw")) as unknown };
      } catch {
        return "That is not valid JSON. Check for a missing comma, quote or bracket.";
      }
    };
  } else if (type === "run_script") {
    const saved = scripts.data?.items ?? [];
    const mode = isAdmin ? scriptMode : "saved";
    const chosen = saved.find((s) => s.id === f("script_id"));
    body = (
      <>
        {isAdmin ? (
          <Segmented
            legend="Script"
            value={scriptMode}
            onChange={setScriptMode}
            options={[
              { value: "saved", label: "A saved script" },
              { value: "write", label: "Write one now" },
            ]}
          />
        ) : (
          <p className="muted">Operators run scripts an administrator has saved. Ask an administrator if the one you need is missing.</p>
        )}
        {mode === "saved" ? (
          saved.length === 0 ? (
            <Note tone="info">
              <p>
                No scripts are saved yet. {isAdmin ? <Link to="/scripts">Save one under Scripts</Link> : "An administrator can save them under Scripts."}
              </p>
            </Note>
          ) : (
            <>
              <SelectField label="Saved script" value={f("script_id")} onChange={set("script_id")} options={[{ value: "", label: "Choose a script" }, ...saved.map((s) => ({ value: s.id, label: s.name }))]} />
              {chosen ? (
                <>
                  {chosen.description ? <p className="muted">{chosen.description}</p> : null}
                  <pre className="output" tabIndex={0} aria-label="Script content">
                    {chosen.content}
                  </pre>
                </>
              ) : null}
            </>
          )
        ) : (
          <>
            <TextArea label="Script" mono rows={8} value={f("script")} onChange={set("script")} autoFocus placeholder="uptime" />
            <SelectField label="Interpreter" value={f("interpreter")} onChange={set("interpreter")} options={INTERPRETERS} help="The default is sh on Linux and macOS, PowerShell on Windows." />
          </>
        )}
        <TextField label="Stop after (seconds)" optional type="number" inputMode="numeric" min={1} value={f("timeout")} onChange={set("timeout")} />
        <Note tone="warning">
          <p>The script runs with administrator rights on {who}.</p>
        </Note>
      </>
    );
    build = () => {
      const timeout = Number.parseInt(f("timeout"), 10);
      if (mode === "saved") return f("script_id") ? { scriptId: f("script_id"), payload: timeout > 0 ? timeout : undefined } : "Choose a script to run.";
      if (!f("script").trim()) return "Write the script to run.";
      const p: Record<string, unknown> = { script: f("script") };
      if (f("interpreter")) p.interpreter = f("interpreter");
      if (timeout > 0) p.timeout_seconds = timeout;
      return { payload: p };
    };
  }

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (busy) return;
    const built = build();
    if (typeof built === "string") {
      setError(built);
      return;
    }
    setBusy(true);
    setError(null);
    try {
      if (built.scriptId) {
        const r = await api.runScript(built.scriptId, { device_ids: devices.map((d) => d.id), timeout_seconds: built.payload as number | undefined });
        await qc.invalidateQueries({ queryKey: ["commands"] });
        done(r as BulkResult);
      } else if (built.reveal) {
        const typed = built.reveal;
        const r = await sendQuiet(type, built.payload);
        const skipped = "skipped" in r ? Object.keys(r.skipped ?? {}).length : 0;
        if (skipped > 0 && arr((r as BulkResult).queued).length === 0) {
          // Nothing was sent, so there is no passcode to hand over: only say why.
          setResult(r as BulkResult);
        } else {
          if (skipped > 0) setRevealResult(r as BulkResult);
          setReveal(typed);
        }
      } else {
        await send(type, built.payload);
      }
    } catch (err) {
      setError(messageOf(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog
      open
      onClose={onClose}
      title={`${label}: ${who}`}
      onSubmit={submit}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            {type === "run_script" ? "Run script" : type === "message" ? "Send message" : label}
          </Button>
        </>
      }
    >
      {info.description ? <p className="muted">{info.description}</p> : null}
      {body}
      {error ? <Note tone="danger">{error}</Note> : null}
    </Dialog>
  );
}

// ---- results ----

/** What the server puts in place of a secret field it will not show. */
const HIDDEN = "(hidden)";

function fieldLabel(key: string): string {
  const words = key.replace(/_/g, " ");
  return words.charAt(0).toUpperCase() + words.slice(1);
}

/**
 * Plain fields of a payload or result, as a short list. Secrets the server
 * replaced with "(hidden)" are shown as muted words, never as a value to copy.
 */
export function Fields({ data, skip = [] }: { data: Record<string, unknown>; skip?: string[] }) {
  const rows = Object.entries(data).filter(([k, v]) => !skip.includes(k) && (typeof v === "string" || typeof v === "number" || typeof v === "boolean") && v !== "");
  if (rows.length === 0) return null;
  return (
    <dl className="cmd__fields">
      {rows.map(([k, v]) => (
        <div key={k}>
          <dt>{fieldLabel(k)}</dt>
          <dd>{v === HIDDEN ? <span className="muted">Hidden</span> : typeof v === "boolean" ? (v ? "Yes" : "No") : String(v)}</dd>
        </div>
      ))}
    </dl>
  );
}

const shown = (v: unknown): v is string => typeof v === "string" && v !== "" && v !== HIDDEN;

function Payload({ cmd }: { cmd: Command }) {
  if (cmd.payload_hidden) return <p className="cmd__hidden">What was sent is hidden for your role.</p>;
  const p = asRecord(cmd.payload);
  if (!p) return cmd.payload !== undefined && cmd.payload !== null ? <RawDisclosure data={cmd.payload} label="View what was sent" /> : null;
  if (cmd.type === "run_script" && typeof p.script === "string") {
    return (
      <div className="cmd__part">
        <p className="cmd__label">
          Script{typeof p.interpreter === "string" && p.interpreter ? ` (${p.interpreter})` : ""}
        </p>
        <pre className="output" tabIndex={0}>
          {p.script}
        </pre>
      </div>
    );
  }
  if (cmd.type === "message" && typeof p.text === "string") {
    return (
      <div className="cmd__part">
        <p className="cmd__label">Message</p>
        <p>{p.text}</p>
      </div>
    );
  }
  if (cmd.type === "lost_mode_on") {
    return (
      <div className="cmd__part">
        <p className="cmd__label">Lock screen message</p>
        {[p.message, p.phone, p.footnote].some(shown) ? <p>{[p.message, p.phone, p.footnote].filter(shown).join(" / ")}</p> : <p className="muted">Hidden</p>}
      </div>
    );
  }
  if (cmd.type === "clear_passcode") {
    return <p className="muted">{p.new_passcode ? "A new passcode was set. Forest does not keep it readable." : "The passcode was removed."}</p>;
  }
  return (
    <>
      <Fields data={p} />
      <RawDisclosure data={cmd.payload} label="View what was sent" />
    </>
  );
}

function Result({ cmd }: { cmd: Command }) {
  if (cmd.result_hidden) {
    // The server withholds the error text together with the result.
    return <p className="cmd__hidden">{cmd.status === "failed" ? "The command failed. The details are hidden for your role." : "The result is hidden for your role."}</p>;
  }
  const r = asRecord(cmd.result);
  const output = r && typeof r.output === "string" ? r.output : "";
  const exit = r && typeof r.exit_code === "number" ? r.exit_code : null;
  const isScript = cmd.type === "run_script";
  const other = r ? Object.keys(r).filter((k) => k !== "output" && k !== "exit_code") : [];
  return (
    <>
      {cmd.error && (cmd.status === "canceled" || cmd.status === "expired") ? (
        // Forest wrote this sentence itself, to say why there is no result.
        <p className="muted">{cmd.error}</p>
      ) : cmd.error ? (
        <Note tone="danger" title="The device reported an error">
          <p>{cmd.error}</p>
        </Note>
      ) : null}
      {isScript && exit !== null && (cmd.status === "succeeded" || cmd.status === "failed") ? (
        <p className="cmd__exit">
          <Badge tone={exit === 0 ? "ok" : "bad"}>Exit code {exit}</Badge>
        </p>
      ) : null}
      {output ? (
        <div className="cmd__part">
          <p className="cmd__label">Output</p>
          <pre className="output" tabIndex={0}>
            {output}
          </pre>
        </div>
      ) : isScript && cmd.status === "succeeded" ? (
        <p className="muted">The script finished without printing anything.</p>
      ) : null}
      {r && other.length > 0 ? <Fields data={r} skip={["output", "exit_code"]} /> : null}
      {other.length > 0 || (!r && cmd.result !== undefined && cmd.result !== null) ? <RawDisclosure data={cmd.result} label="View the full result" /> : null}
    </>
  );
}

const ACTIVE = new Set(["queued", "sent"]);

/** True when any command may still change, so the list should keep reloading. */
export function anyActive(cmds: Command[] | undefined): boolean {
  return Boolean(cmds?.some((c) => ACTIVE.has(c.status)));
}

export function CommandItem({ cmd, device, defaultOpen }: { cmd: Command; device?: React.ReactNode; defaultOpen?: boolean }) {
  const [open, setOpen] = useState(Boolean(defaultOpen));
  const can = useCan();
  const toast = useToast();
  const qc = useQueryClient();
  const st = COMMAND_STATUS[cmd.status] ?? { label: cmd.status, tone: "muted" as const };
  const cancel = useMutation({
    mutationFn: () => api.cancelCommand(cmd.id),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ["commands"] });
      toast.ok("Canceled");
    },
    onError: (e) => toast.error(e),
  });
  const panel = `cmd-${cmd.id}`;
  return (
    <li className={cx("cmd", open && "cmd--open")}>
      <div className="cmd__row">
        <button type="button" className="cmd__toggle" aria-expanded={open} aria-controls={panel} onClick={() => setOpen((o) => !o)}>
          <Icon name={COMMANDS[cmd.type]?.icon ?? "list"} />
          <span className="cmd__title">{commandLabel(cmd.type)}</span>
          <Icon name="chevronDown" size={15} className="cmd__chev" />
        </button>
        {device ? <span className="cmd__device">{device}</span> : null}
        <span className="cmd__status">
          <Badge tone={st.tone}>{st.label}</Badge>
        </span>
        <span className="cmd__when muted" title={formatDateTime(cmd.created_at)}>
          {relativeTime(cmd.created_at)}
          {cmd.created_by ? ` by ${cmd.created_by}` : ""}
        </span>
        {/* A sent command may already be on the device: canceling only stops Forest waiting and re-sending. */}
        {cmd.status === "queued" || cmd.status === "sent" ? (
          <Button size="sm" variant="ghost" busy={cancel.isPending} blocked={can("operator")} onClick={() => cancel.mutate()}>
            {cmd.status === "sent" ? "Stop waiting" : "Cancel"}
          </Button>
        ) : null}
      </div>
      {open ? (
        <div className="cmd__detail" id={panel}>
          <p className="muted">
            Sent {formatDateTime(cmd.created_at)} through {channelLabel(cmd.channel)}
            {cmd.status === "queued" ? ". Waiting for the device to check in." : cmd.status === "sent" ? ". The device has it; waiting for the result." : `. Last update ${relativeTime(cmd.updated_at)}.`}
          </p>
          <Payload cmd={cmd} />
          <Result cmd={cmd} />
        </div>
      ) : null}
    </li>
  );
}

export function CommandList({ commands, index, openFirst }: { commands: Command[]; index?: Map<string, Device>; openFirst?: boolean }) {
  return (
    <ul className="cmds">
      {commands.map((c, i) => (
        <CommandItem key={c.id} cmd={c} defaultOpen={openFirst && i === 0} device={index ? <DeviceRef id={c.device_id} index={index} /> : undefined} />
      ))}
    </ul>
  );
}
