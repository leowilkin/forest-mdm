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
  devices: (Pick<Device, "id" | "name"> & Partial<Pick<Device, "platform" | "facts" | "channels">>)[];
}

/**
 * What carries a command to an Android device. Forest sends through Android
 * management (Google) when the device has that channel and through the Forest
 * agent otherwise, and the two end a device's management very differently.
 * Undefined when the device is not Android or its channels are not known.
 */
function androidVia(d: Target["devices"][number] | undefined): "android" | "agent" | undefined {
  if (d?.platform !== "android") return undefined;
  const channels = arr(d.channels).map((c) => c.channel);
  return channels.includes("android") ? "android" : channels.includes("agent") ? "agent" : undefined;
}

/**
 * How unenrolling an Android device ends:
 * - "release": the Forest agent gives up device ownership and erases nothing.
 * - "erase": Android management factory-resets a fully managed device.
 * - "profile": Android management deletes the work profile of a personally owned device.
 * - "unsure": Google has not said it is personally owned with a work profile, so the server
 *   refuses without an explicit erase and the whole device may be erased.
 */
function androidUnenroll(d: Target["devices"][number] | undefined): "release" | "erase" | "profile" | "unsure" | undefined {
  const via = androidVia(d);
  if (via === "agent") return "release";
  if (via !== "android") return undefined;
  if (d?.facts?.supervised === true) return "erase";
  return d?.facts?.supervised === false && personallyOwned(d) ? "profile" : "unsure";
}

function personallyOwned(d: Target["devices"][number]): boolean {
  return asRecord(d.facts?.extra)?.android_ownership === "PERSONALLY_OWNED";
}

/** The three ways the Apple channel accepts an app to install. It uses one, so the dialog asks for one. */
type AppSource = "store" | "bundle" | "manifest";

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
    const name = devices[0]?.name;
    // Android management removes a device at Google; the Forest agent on Android only steps down as device owner.
    const leaving = type === "unenroll" ? androidUnenroll(one) : undefined;
    const erases = leaving === "erase" || leaving === "unsure";
    // Wiping a device with a work profile removes the profile; only on a personally owned one is the rest certainly kept.
    const workProfile = wipe && one !== undefined && androidVia(one) === "android" && one.facts?.supervised === false;
    const profile = workProfile && personallyOwned(one);
    const typed = wipe || erases || leaving === "profile";
    return (
      <ConfirmDialog
        open
        onClose={onClose}
        title={`${label} ${devices.length === 1 ? devices[0].name : who}?`}
        confirmLabel={
          wipe
            ? profile
              ? "Remove the work profile"
              : "Wipe this device"
            : leaving === "erase"
              ? "Unenroll and erase"
              : leaving === "unsure"
                ? "Unenroll, even if it erases"
                : leaving === "profile"
                  ? "Unenroll and remove the work profile"
                  : type === "unenroll"
                    ? "Unenroll"
                    : label
        }
        danger={info?.danger}
        typeToConfirm={typed ? name : undefined}
        typeLabel={typed ? `Type the device name (${name}) to confirm` : undefined}
        onConfirm={() => send(type, erases ? { erase: true } : undefined)}
      >
        <p>{info?.description ?? `Sends the ${type} command.`}</p>
        {wipe && profile ? (
          <Note tone="danger">
            <p>
              <strong>{name}</strong> is a personal device with a work profile. The work profile and everything in it will be removed. Personal apps and data are not touched; Forest cannot erase the whole phone. This cannot be
              undone.
            </p>
          </Note>
        ) : wipe && workProfile ? (
          <Note tone="danger">
            <p>
              <strong>{name}</strong> has a work profile, but Google does not report it as personally owned. The work profile and everything in it will be removed, and Forest cannot promise that the rest of the device is kept. This cannot
              be undone.
            </p>
          </Note>
        ) : wipe ? (
          <Note tone="danger">
            <p>
              Everything on <strong>{name}</strong> will be erased. This cannot be undone or canceled once the device receives it.
            </p>
          </Note>
        ) : null}
        {leaving === "erase" ? (
          <Note tone="danger">
            <p>
              <strong>{name}</strong> is a fully managed Android device. It can only leave management by being erased, so unenrolling it factory-resets it. This cannot be undone.
            </p>
          </Note>
        ) : leaving === "unsure" ? (
          <Note tone="danger">
            <p>
              Google has not told Forest that <strong>{name}</strong> is a personally owned device with a work profile, so unenrolling it may erase the whole device and not only a work profile. This cannot be undone.
            </p>
          </Note>
        ) : leaving === "profile" ? (
          <Note tone="danger">
            <p>
              <strong>{name}</strong> is a personal device with a work profile. Unenrolling it removes the work profile and everything in it. Personal apps and data are not touched. This cannot be undone.
            </p>
          </Note>
        ) : leaving === "release" ? (
          <p>
            <strong>{name}</strong> will stop being managed: the Forest agent lifts its restrictions and kiosk mode and gives up device ownership. Nothing on the device is erased, and the apps Forest installed stay on it. To manage it
            with the Forest agent again, the device has to be factory-reset and enrolled from its first setup screen.
          </p>
        ) : type === "unenroll" ? (
          <p>
            <strong>{name}</strong> will stop being managed: policies are removed and it no longer accepts commands. To manage it again it has to be enrolled again.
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
    // Apple needs a message or a phone number. Android management needs neither: it shows a standard message.
    const needsContact = !devices.every((d) => d.platform === "android");
    body = (
      <>
        <TextArea
          label="Message on the lock screen"
          optional
          value={f("message")}
          onChange={set("message")}
          rows={2}
          autoFocus
          help={needsContact ? "Enter a message, a phone number, or both." : "Leave empty to show a standard message that asks for the device to be returned to your organization."}
        />
        <TextField label="Phone number to call" optional type="tel" value={f("phone")} onChange={set("phone")} />
        <TextField label="Footnote" optional value={f("footnote")} onChange={set("footnote")} />
      </>
    );
    build = () => {
      if (needsContact && !f("message").trim() && !f("phone").trim()) return "Enter a message or a phone number to show on the lock screen.";
      const p: Record<string, string> = {};
      if (f("message").trim()) p.message = f("message").trim();
      if (f("phone").trim()) p.phone = f("phone").trim();
      if (f("footnote").trim()) p.footnote = f("footnote").trim();
      return { payload: p };
    };
  } else if (type === "install_app") {
    const source = (f("source") || "store") as AppSource;
    body = (
      <>
        <p>Only devices managed with Apple MDM accept this command: Mac, iPhone, iPad and Apple TV. The device may first ask the person to agree, and an App Store app may need a license.</p>
        <Segmented
          legend="Which app"
          value={source}
          onChange={(v) => setFields((cur) => ({ ...cur, source: v }))}
          options={[
            { value: "store", label: "By App Store ID" },
            { value: "bundle", label: "By bundle identifier" },
            { value: "manifest", label: "From an app manifest" },
          ]}
        />
        {source === "store" ? (
          <TextField
            label="App Store ID"
            value={f("itunes_store_id")}
            onChange={set("itunes_store_id")}
            autoFocus
            inputMode="numeric"
            className="input--mono"
            help="The number after “id” in the app's App Store address, for example 1234567890."
          />
        ) : source === "bundle" ? (
          <TextField label="Bundle identifier" value={f("id")} onChange={set("id")} autoFocus className="input--mono" help="The App Store app's bundle identifier, for example test.example.notes." />
        ) : (
          <TextField
            label="Manifest address"
            type="url"
            value={f("url")}
            onChange={set("url")}
            autoFocus
            placeholder="https://files.example.test/notes/manifest.plist"
            help="The https address of an app manifest: a property list that points to the .ipa for iPhone and iPad, or to the signed .pkg for a Mac. The address of the installer itself does not work."
          />
        )}
      </>
    );
    build = () => {
      if (source === "store") {
        const n = f("itunes_store_id").trim();
        if (!/^[0-9]+$/.test(n) || !Number.isSafeInteger(Number(n)) || Number(n) < 1) return "Enter the App Store ID as a number, for example 1234567890.";
        return { payload: { itunes_store_id: Number(n) } };
      }
      if (source === "bundle") return f("id").trim() ? { payload: { id: f("id").trim() } } : "Enter the bundle identifier.";
      const address = f("url").trim();
      // The same check the server makes: https, a host, and no sign-in details in the address.
      const u = URL.canParse(address) ? new URL(address) : null;
      const ok = u !== null && u.protocol === "https:" && u.hostname !== "" && u.username === "" && u.password === "";
      return ok ? { payload: { url: address } } : "Enter the https address of the app manifest.";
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
