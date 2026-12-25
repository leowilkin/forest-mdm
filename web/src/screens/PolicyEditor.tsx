// The policy editor: a real form over PolicySpec. Every setting says which
// platforms can enforce it, taken from what the server's channels report, so
// the hints are exactly what reaches devices.
import { createContext, useContext, useEffect, useMemo, useState } from "react";
import type { ReactNode } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError, fieldsOf } from "../api/client";
import { api } from "../api/endpoints";
import type { Capabilities, Platform, Policy } from "../api/types";
import { arr } from "../api/types";
import { POLICY_STATUS, channelLabel } from "../lib/labels";
import { plural, relativeTime } from "../lib/format";
import { PLATFORMS, platformIcon, platformLabel, platformList } from "../lib/platform";
import { RESTRICTIONS, supportFor } from "../policy/settings";
import { countManaged, emptyApp, emptyCsp, emptyForm, emptyScript, emptyWifi, formToSpec, specToForm, withheld } from "../policy/spec";
import type { AppForm, PolicyForm, Tri } from "../policy/spec";
import { roleAllows, useRole, useTitle } from "../session";
import { ConfirmDialog } from "../ui/Dialog";
import { Icon } from "../ui/Icon";
import { TabPanel, Tabs } from "../ui/Tabs";
import { useToast } from "../ui/Toast";
import { Badge, Button, Card, ErrorNote, Loading, Note, PageHeader } from "../ui/core";
import { CheckField, CheckGroup, Segmented, SelectField, Switch, TextArea, TextField } from "../ui/form";
import { NotFound } from "./NotFound";
import { DeviceRef, useDeviceIndex, useGroups } from "./shared";

// ---- which platforms enforce a setting ----

/** Ids of the channels that are set up, from channels.list. Undefined while unknown. */
const ReadyChannels = createContext<ReadonlySet<string> | undefined>(undefined);

export function Supports({ caps, setting }: { caps: Capabilities | undefined; setting: string }) {
  const ready = useContext(ReadyChannels);
  if (!caps) return null;
  const support = supportFor(caps, setting, ready);
  const on = support.filter((s) => s.channels.length > 0);
  const later = support.filter((s) => s.channels.length === 0 && s.pending.length > 0);
  const off = support.filter((s) => s.channels.length === 0 && s.pending.length === 0);
  const laterChannels = [...new Set(later.flatMap((s) => s.pending))];
  const laterText =
    later.length > 0 ? `${platformList(later.map((s) => s.platform))} once ${laterChannels.join(" and ")} ${laterChannels.length === 1 ? "is" : "are"} set up` : "";
  if (on.length === 0) {
    return (
      <p className="caps caps--none">
        <Icon name="warning" size={15} />
        {later.length > 0
          ? `Not enforced yet. It will work on ${laterText}.`
          : "Nothing Forest is connected to can enforce this yet, on any platform. It is saved but has no effect."}
      </p>
    );
  }
  return (
    <div className="caps">
      <span className="caps__lead">Enforced on</span>
      <ul className="caps__list">
        {on.map((s) => (
          <li key={s.platform} className="caps__on" title={`Through ${s.channels.join(" and ")}`}>
            <Icon name={platformIcon(s.platform)} size={14} />
            {platformLabel(s.platform)}
            <span className="sr-only"> through {s.channels.join(" and ")}</span>
          </li>
        ))}
      </ul>
      {later.length > 0 ? <span className="caps__later">Also on {laterText}</span> : null}
      {off.length > 0 ? <span className="caps__off">Not on {platformList(off.map((s) => s.platform)).replace(/ and /, " or ")}</span> : null}
    </div>
  );
}

function Section({
  id,
  title,
  lead,
  caps,
  setting,
  on,
  onToggle,
  children,
}: {
  id: string;
  title: string;
  lead?: string;
  caps?: Capabilities;
  setting?: string;
  /** For sections that are managed as a whole. */
  on?: boolean;
  onToggle?: (v: boolean) => void;
  children?: ReactNode;
}) {
  return (
    <section className={"psec" + (on === false ? " psec--off" : "")} id={`sec-${id}`} aria-labelledby={`sec-${id}-h`}>
      <div className="psec__head">
        <div>
          <h2 id={`sec-${id}-h`}>{title}</h2>
          {lead ? <p className="muted">{lead}</p> : null}
          {setting ? <Supports caps={caps} setting={setting} /> : null}
        </div>
        {onToggle ? <Switch checked={Boolean(on)} onChange={onToggle} label={on ? "Managed" : "Not managed"} /> : null}
      </div>
      {on === false ? null : children ? <div className="psec__body">{children}</div> : null}
    </section>
  );
}

const TRI: { value: Tri; label: string }[] = [
  { value: "unmanaged", label: "Not managed" },
  { value: "allowed", label: "Allow" },
  { value: "blocked", label: "Block" },
];

const SECURITY = [
  { value: "wpa2", label: "WPA2 (password)" },
  { value: "wpa3", label: "WPA3 (password)" },
  { value: "wpa2_enterprise", label: "WPA2 Enterprise" },
  { value: "none", label: "Open, no password" },
];

const INTERPRETERS = [
  { value: "", label: "Default for the platform" },
  { value: "sh", label: "sh" },
  { value: "bash", label: "bash" },
  { value: "zsh", label: "zsh" },
  { value: "powershell", label: "PowerShell" },
  { value: "python", label: "Python" },
];

const CSP_FORMATS = [
  { value: "", label: "Text (chr)" },
  { value: "int", label: "Number (int)" },
  { value: "bool", label: "True or false (bool)" },
  { value: "b64", label: "Base64 (b64)" },
  { value: "xml", label: "XML" },
];

/** Picks an app from the library, and optionally pins one of its versions. */
function LibraryApp({ row, onPatch, library }: { row: AppForm; onPatch: (p: Partial<AppForm>) => void; library: LibraryApps }) {
  const one = useQuery({ queryKey: ["apps", "one", row.app_id], queryFn: () => api.app(row.app_id), enabled: row.app_id !== "" });
  const versions = arr(one.data?.versions);
  const missing = row.app_id !== "" && !library.items.some((a) => a.id === row.app_id);
  return (
    <>
      <SelectField
        label="App"
        value={row.app_id}
        onChange={(e) => onPatch({ app_id: e.target.value, version_id: "" })}
        options={[
          { value: "", label: library.items.length ? "Choose an app" : "The library is empty" },
          ...(missing ? [{ value: row.app_id, label: row.name || "An app no longer in the library" }] : []),
          ...library.items.map((a) => ({ value: a.id, label: `${a.name} (${platformList(arr(a.platforms) as Platform[])})` })),
        ]}
      />
      <SelectField
        label="Version"
        value={row.version_id}
        disabled={row.app_id === ""}
        onChange={(e) => onPatch({ version_id: e.target.value })}
        help={row.version_id ? "Devices stay on this version until you change it." : "Each new upload goes to devices on its own."}
        options={[{ value: "", label: one.data?.latest ? `Newest, now ${one.data.latest.label}` : "Newest" }, ...versions.map((v) => ({ value: v.id, label: `Only ${v.label}` }))]}
      />
    </>
  );
}

interface LibraryApps {
  items: { id: string; name: string; platforms?: string[] | null }[];
}

function AppRows({ legend, rows, onChange, withUrl, addLabel, library }: { legend: string; rows: AppForm[]; onChange: (rows: AppForm[]) => void; withUrl?: boolean; addLabel: string; library?: LibraryApps }) {
  const patch = (i: number, p: Partial<AppForm>) => onChange(rows.map((r, j) => (j === i ? { ...r, ...p } : r)));
  return (
    <fieldset className="rows">
      <legend>{legend}</legend>
      {rows.length === 0 ? <p className="muted">None.</p> : null}
      {rows.map((a, i) => {
        const fromLibrary = a.app_id !== "" || a.platform === LIBRARY;
        return (
          <div className="rowitem" key={i}>
            {library ? (
              <Segmented
                legend={`Where app ${i + 1} comes from`}
                hideLegend
                value={fromLibrary ? "library" : "store"}
                onChange={(v) => patch(i, v === "library" ? { ...emptyApp(LIBRARY) } : { ...emptyApp(a.platform === LIBRARY ? "ios" : a.platform) })}
                options={[
                  { value: "library", label: "From the app library" },
                  { value: "store", label: "By identifier" },
                ]}
              />
            ) : null}
            <div className={"formgrid " + (fromLibrary ? "formgrid--2" : withUrl ? "formgrid--4" : "formgrid--3")}>
              {fromLibrary && library ? (
                <LibraryApp row={a} library={library} onPatch={(p) => patch(i, p)} />
              ) : (
                <>
                  <SelectField label="Platform" value={a.platform} onChange={(e) => patch(i, { platform: e.target.value })} options={PLATFORMS.map((p) => ({ value: p, label: platformLabel(p) }))} />
                  <TextField label="App identifier" value={a.id} onChange={(e) => patch(i, { id: e.target.value })} className="input--mono" placeholder="com.example.app" />
                  <TextField label="Name" optional value={a.name} onChange={(e) => patch(i, { name: e.target.value })} />
                  {withUrl ? <TextField label="Installer address" optional type="url" value={a.url} onChange={(e) => patch(i, { url: e.target.value })} /> : null}
                </>
              )}
            </div>
            <Button size="sm" variant="ghost" icon="trash" onClick={() => onChange(rows.filter((_, j) => j !== i))}>
              Remove<span className="sr-only"> app {i + 1}</span>
            </Button>
          </div>
        );
      })}
      <Button size="sm" icon="plus" onClick={() => onChange([...rows, emptyApp(rows[rows.length - 1]?.platform)])}>
        {addLabel}
      </Button>
    </fieldset>
  );
}

/** Marks a new row as "from the library" until an app is picked; never sent. */
const LIBRARY = "library";

// ---- per-device results ----

function StatusTab({ policy }: { policy: Policy }) {
  const status = useQuery({ queryKey: ["policies", "status", policy.id], queryFn: () => api.policyStatus(policy.id), refetchInterval: 10_000 });
  const index = useDeviceIndex();
  if (status.isPending) return <Loading label="Loading device results" />;
  if (status.isError) return <ErrorNote error={status.error} retry={() => void status.refetch()} />;
  const rows = status.data.items;
  if (rows.length === 0) {
    return (
      <Note tone="info">
        <p>{arr(policy.group_ids).length === 0 ? "This policy is not assigned to a group yet, so it reaches no devices." : !policy.enabled ? "This policy is turned off, so it is not sent to devices." : "No device in the assigned groups has picked this policy up yet."}</p>
      </Note>
    );
  }
  const counts = new Map<string, number>();
  rows.forEach((r) => counts.set(r.status, (counts.get(r.status) ?? 0) + 1));
  return (
    <div className="stack">
      <p className="row">
        {[...counts.entries()].map(([k, n]) => {
          const st = POLICY_STATUS[k] ?? { label: k, tone: "muted" as const };
          return (
            <Badge key={k} tone={st.tone}>
              {n} {st.label.toLowerCase()}
            </Badge>
          );
        })}
      </p>
      <Card flush>
        <div className="tablewrap">
          <table className="table">
            <caption className="sr-only">How {policy.name} applied on each device</caption>
            <thead>
              <tr>
                <th scope="col">Device</th>
                <th scope="col">Result</th>
                <th scope="col" className="col-md">
                  Through
                </th>
                <th scope="col" className="col-md">
                  Updated
                </th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => {
                const st = POLICY_STATUS[r.status] ?? { label: r.status, tone: "muted" as const };
                return (
                  <tr key={`${r.device_id}-${r.channel}`}>
                    <td>
                      <DeviceRef id={r.device_id} index={index.map} />
                    </td>
                    <td>
                      <Badge tone={st.tone}>{st.label}</Badge>
                      {r.version !== policy.version && r.status !== "pending" ? <div className="table__sub">For an earlier version of this policy</div> : null}
                      {r.detail ? <div className="table__sub">{r.detail}</div> : null}
                    </td>
                    <td className="col-md">{channelLabel(r.channel)}</td>
                    <td className="col-md">{relativeTime(r.updated_at)}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </Card>
    </div>
  );
}

// ---- the page ----

const NAV: [id: string, label: string][] = [
  ["basics", "Name and assignment"],
  ["passcode", "Passcode"],
  ["disk", "Disk encryption"],
  ["firewall", "Firewall"],
  ["screenlock", "Screen lock"],
  ["updates", "OS updates"],
  ["restrictions", "Restrictions"],
  ["wifi", "Wi-Fi"],
  ["apps", "Apps"],
  ["kiosk", "Kiosk mode"],
  ["scripts", "Scripts"],
  ["custom", "Advanced"],
];

/**
 * The editor is remounted for each policy, so the form of one policy can never
 * be carried over to, and saved onto, another.
 */
export function PolicyPage() {
  const { id = "" } = useParams();
  return <PolicyEditorFor key={id} id={id} />;
}

function PolicyEditorFor({ id }: { id: string }) {
  const isNew = id === "new";
  const role = useRole();
  const isAdmin = roleAllows(role, "admin");
  const navigate = useNavigate();
  const qc = useQueryClient();
  const toast = useToast();

  const q = useQuery({ queryKey: ["policies", "one", id], queryFn: () => api.policy(id), enabled: !isNew, retry: (n, e) => !(e instanceof ApiError && e.status === 404) && n < 2 });
  const caps = useQuery({ queryKey: ["capabilities"], queryFn: api.capabilities, staleTime: 60_000 }).data;
  const library = useQuery({ queryKey: ["apps"], queryFn: api.apps, staleTime: 30_000 }).data ?? { items: [] };
  const groups = useGroups();
  const channels = useQuery({ queryKey: ["channels"], queryFn: api.channels, staleTime: 60_000 }).data;
  const readyChannels = useMemo(() => (channels ? new Set(arr(channels.items).filter((c) => c.ready).map((c) => c.id)) : undefined), [channels]);

  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [enabled, setEnabled] = useState(true);
  const [priority, setPriority] = useState("0");
  const [groupIds, setGroupIds] = useState<string[]>([]);
  const [form, setForm] = useState<PolicyForm>(emptyForm);
  const [loadedVersion, setLoadedVersion] = useState<string | null>(isNew ? "new" : null);
  const [changing, setChanging] = useState<Set<number>>(new Set());
  const [dirty, setDirty] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [clientErrors, setClientErrors] = useState<Record<string, string>>({});
  const [deleting, setDeleting] = useState(false);
  const [tab, setTab] = useState("settings");

  const policy = q.data;
  useTitle(isNew ? "New policy" : (policy?.name ?? "Policy"));

  // Load the server's copy into the form once per saved version, so background
  // refetches never overwrite what someone is typing.
  useEffect(() => {
    if (!policy) return;
    if (policy.id !== id) return;
    const key = `${policy.id}:${policy.version}:${policy.updated_at}`;
    if (loadedVersion === key) return;
    if (dirty && loadedVersion !== null) return;
    setName(policy.name);
    setDescription(policy.description ?? "");
    setEnabled(policy.enabled);
    setPriority(String(policy.priority));
    setGroupIds(arr(policy.group_ids));
    setForm(specToForm(policy.spec ?? {}));
    setChanging(new Set());
    setLoadedVersion(key);
    setDirty(false);
  }, [policy, loadedVersion, dirty, id]);

  const managed = useMemo(() => countManaged(form), [form]);

  if (!isNew && q.isPending) return <Loading label="Loading policy" />;
  if (!isNew && q.isError) {
    if (q.error instanceof ApiError && q.error.status === 404) return <NotFound what="policy" />;
    return <ErrorNote error={q.error} retry={() => void q.refetch()} />;
  }

  const hiddenParts = withheld(form);
  const readOnly = !isAdmin || hiddenParts;
  const fe = { ...fieldsOf(error), ...clientErrors };

  const edit = (f: (cur: PolicyForm) => PolicyForm) => {
    setForm(f);
    setDirty(true);
  };
  const sec = <K extends keyof PolicyForm>(k: K, p: Partial<PolicyForm[K]>) => edit((cur) => ({ ...cur, [k]: { ...(cur[k] as object), ...p } }));
  const touch = <T,>(setter: (v: T) => void) => (v: T) => {
    setter(v);
    setDirty(true);
  };

  const save = async () => {
    if (readOnly) return;
    const { spec, errors } = formToSpec(form);
    setClientErrors(errors);
    if (!name.trim()) {
      setClientErrors({ ...errors, name: "Give the policy a name." });
      document.getElementById("sec-basics")?.scrollIntoView({ block: "start" });
      return;
    }
    if (Object.keys(errors).length > 0) {
      document.getElementById("sec-custom")?.scrollIntoView({ block: "start" });
      return;
    }
    setBusy(true);
    setError(null);
    try {
      const body = { name: name.trim(), description: description.trim(), enabled, priority: Number.parseInt(priority, 10) || 0, spec, group_ids: groupIds };
      const saved = isNew ? await api.createPolicy(body) : await api.updatePolicy(id, body);
      setDirty(false);
      setLoadedVersion(null);
      qc.setQueryData(["policies", "one", saved.id], saved);
      await qc.invalidateQueries({ queryKey: ["policies"] });
      await qc.invalidateQueries({ queryKey: ["devices"] });
      toast.ok(isNew ? `Created ${saved.name}` : "Policy saved");
      if (isNew) void navigate(`/policies/${saved.id}`, { replace: true });
    } catch (e) {
      setError(e);
      window.scrollTo({ top: 0 });
    } finally {
      setBusy(false);
    }
  };

  const groupOptions = (groups.data?.items ?? []).map((g) => ({ value: g.id, label: g.builtin ? `${g.name} (every device)` : `${g.name} (${g.device_count})` }));
  const wifiPatch = (i: number, p: Partial<PolicyForm["wifi"][number]>) => edit((cur) => ({ ...cur, wifi: cur.wifi.map((w, j) => (j === i ? { ...w, ...p } : w)) }));
  const scriptPatch = (i: number, p: Partial<PolicyForm["scripts"][number]>) => edit((cur) => ({ ...cur, scripts: cur.scripts.map((s, j) => (j === i ? { ...s, ...p } : s)) }));
  const custom = (p: Partial<PolicyForm["custom"]>) => sec("custom", p);

  const settings = (
    <ReadyChannels.Provider value={readyChannels}>
    <div className="peditor">
      <nav className="peditor__nav" aria-label="Policy sections">
        <ul>
          {NAV.map(([sid, label]) => (
            <li key={sid}>
              <a href={`#sec-${sid}`}>{label}</a>
            </li>
          ))}
        </ul>
      </nav>

      <form
        className="peditor__form"
        noValidate
        onSubmit={(e) => {
          e.preventDefault();
          void save();
        }}
      >
        {error ? <ErrorNote error={error} /> : null}
        {!isAdmin ? (
          <Note tone="info">
            <p>You can read this policy. Only administrators can change policies.</p>
          </Note>
        ) : null}
        {isAdmin && hiddenParts ? (
          <Note tone="warning" title="Part of this policy is hidden, so it cannot be saved from here">
            <p>Saving would erase the hidden parts. Sign in as an administrator with full access to change it.</p>
          </Note>
        ) : null}

        <fieldset className="plain" disabled={readOnly}>
          <Section id="basics" title="Name and assignment">
            <TextField label="Name" value={name} onChange={(e) => touch(setName)(e.target.value)} error={fe.name} required placeholder="Baseline security" />
            <TextField label="Description" optional value={description} onChange={(e) => touch(setDescription)(e.target.value)} error={fe.description} />
            {groupOptions.length > 0 ? (
              <CheckGroup legend="Applies to devices in" help="A device gets the policy when it is in any ticked group. With none ticked the policy is saved but reaches nobody." values={groupIds} onChange={touch(setGroupIds)} options={groupOptions} />
            ) : null}
            <div className="formgrid formgrid--2">
              <TextField
                label="Priority"
                type="number"
                inputMode="numeric"
                value={priority}
                onChange={(e) => touch(setPriority)(e.target.value)}
                error={fe.priority}
                help="When two policies set the same thing on one device, the higher number wins."
              />
              <div className="field">
                <span className="field__label">Status</span>
                <Switch checked={enabled} onChange={touch(setEnabled)} label={enabled ? "On: sent to devices" : "Off: kept here, not sent"} />
              </div>
            </div>
          </Section>

          <Section id="passcode" title="Passcode" lead="Require a passcode or password to unlock the device." caps={caps} setting="passcode" on={form.passcode.on} onToggle={(v) => sec("passcode", { on: v })}>
            <CheckField label="A passcode is required" checked={form.passcode.required} onChange={(e) => sec("passcode", { required: e.target.checked })} />
            <div className="formgrid formgrid--3">
              <TextField label="Shortest length" optional type="number" inputMode="numeric" min={0} value={form.passcode.min_length} onChange={(e) => sec("passcode", { min_length: e.target.value })} />
              <TextField label="Must change every (days)" optional type="number" inputMode="numeric" min={0} value={form.passcode.max_age_days} onChange={(e) => sec("passcode", { max_age_days: e.target.value })} help="Empty means it never expires." />
              <TextField label="Remember previous passcodes" optional type="number" inputMode="numeric" min={0} value={form.passcode.history} onChange={(e) => sec("passcode", { history: e.target.value })} help="This many old passcodes cannot be reused." />
              <TextField
                label="Wrong attempts allowed"
                optional
                type="number"
                inputMode="numeric"
                min={0}
                value={form.passcode.max_failed_attempts}
                onChange={(e) => sec("passcode", { max_failed_attempts: e.target.value })}
                help="After this many the device is erased or locked out, depending on the platform."
              />
            </div>
            <CheckField label="Must mix letters and numbers" checked={form.passcode.require_alphanumeric} onChange={(e) => sec("passcode", { require_alphanumeric: e.target.checked })} />
            <CheckField label="Must include a symbol" checked={form.passcode.require_complex} onChange={(e) => sec("passcode", { require_complex: e.target.checked })} />
          </Section>

          <Section
            id="disk"
            title="Disk encryption"
            lead="FileVault on macOS, BitLocker on Windows, LUKS on Linux, device encryption on phones."
            caps={caps}
            setting="disk_encryption"
            on={form.disk_encryption.on}
            onToggle={(v) => sec("disk_encryption", { on: v })}
          >
            <CheckField label="The disk must be encrypted" checked={form.disk_encryption.required} onChange={(e) => sec("disk_encryption", { required: e.target.checked })} />
            <CheckField
              label="Keep a recovery key in Forest"
              help="Where the platform allows it, so a locked-out device can be recovered."
              checked={form.disk_encryption.escrow_key}
              onChange={(e) => sec("disk_encryption", { escrow_key: e.target.checked })}
            />
          </Section>

          <Section id="firewall" title="Firewall" caps={caps} setting="firewall" on={form.firewall.on} onToggle={(v) => sec("firewall", { on: v })}>
            <Segmented
              legend="The firewall must be"
              value={form.firewall.enabled ? "on" : "off"}
              onChange={(v) => sec("firewall", { enabled: v === "on" })}
              options={[
                { value: "on", label: "On" },
                { value: "off", label: "Off" },
              ]}
            />
            <CheckField label="Block all incoming connections" help="Except the essentials the system needs." checked={form.firewall.block_incoming} onChange={(e) => sec("firewall", { block_incoming: e.target.checked })} />
            <CheckField label="Stealth mode" help="Do not answer probes such as ping." checked={form.firewall.stealth_mode} onChange={(e) => sec("firewall", { stealth_mode: e.target.checked })} />
          </Section>

          <Section id="screenlock" title="Screen lock" lead="Lock the screen when the device sits idle." caps={caps} setting="screen_lock" on={form.screen_lock.on} onToggle={(v) => sec("screen_lock", { on: v })}>
            <div className="formgrid formgrid--2">
              <TextField label="Lock after (idle minutes)" type="number" inputMode="numeric" min={1} value={form.screen_lock.max_idle_minutes} onChange={(e) => sec("screen_lock", { max_idle_minutes: e.target.value })} />
              <TextField
                label="Ask for the passcode after (seconds)"
                optional
                type="number"
                inputMode="numeric"
                min={0}
                value={form.screen_lock.grace_seconds}
                onChange={(e) => sec("screen_lock", { grace_seconds: e.target.value })}
                help="Empty means straight away."
              />
            </div>
          </Section>

          <Section id="updates" title="OS updates" caps={caps} setting="os_updates" on={form.os_updates.on} onToggle={(v) => sec("os_updates", { on: v })}>
            <CheckField label="Download and install OS updates automatically" checked={form.os_updates.auto_install} onChange={(e) => sec("os_updates", { auto_install: e.target.checked })} />
            <div className="formgrid formgrid--2">
              <TextField label="Hold new updates back for (days)" optional type="number" inputMode="numeric" min={0} value={form.os_updates.defer_days} onChange={(e) => sec("os_updates", { defer_days: e.target.value })} />
              <TextField label="Must be installed within (days)" optional type="number" inputMode="numeric" min={0} value={form.os_updates.deadline_days} onChange={(e) => sec("os_updates", { deadline_days: e.target.value })} />
            </div>
            <fieldset className="rows">
              <legend>Oldest OS version allowed</legend>
              <p className="muted">A device on an older version is marked not compliant. Leave a platform empty to accept any version.</p>
              <div className="formgrid formgrid--4">
                {PLATFORMS.map((p) => (
                  <TextField
                    key={p}
                    label={platformLabel(p)}
                    value={form.os_updates.min_version[p] ?? ""}
                    onChange={(e) => sec("os_updates", { min_version: { ...form.os_updates.min_version, [p]: e.target.value } })}
                    placeholder="Any"
                  />
                ))}
              </div>
            </fieldset>
          </Section>

          <Section id="restrictions" title="Restrictions" lead="Leave a row on Not managed to let the device or the person decide.">
            <ul className="restrict">
              {RESTRICTIONS.map((r) => (
                <li key={r.key} className={form.restrictions[r.key] === "unmanaged" ? undefined : "restrict__set"}>
                  <div className="restrict__text">
                    <p className="restrict__name">{r.label}</p>
                    <p className="muted">{r.help}</p>
                    <Supports caps={caps} setting={`restrictions.${r.key}`} />
                  </div>
                  <Segmented legend={r.label} hideLegend value={form.restrictions[r.key]} onChange={(v) => edit((cur) => ({ ...cur, restrictions: { ...cur.restrictions, [r.key]: v } }))} options={TRI} />
                </li>
              ))}
            </ul>
          </Section>

          <Section id="wifi" title="Wi-Fi" lead="Networks devices join without anyone typing the password." caps={caps} setting="wifi">
            {form.wifi.map((w, i) => {
              const typing = !w.stored || changing.has(i);
              return (
                <div className="rowitem" key={i}>
                  <div className="formgrid formgrid--2">
                    <TextField label="Network name (SSID)" value={w.ssid} onChange={(e) => wifiPatch(i, { ssid: e.target.value })} />
                    <SelectField label="Security" value={w.security} onChange={(e) => wifiPatch(i, { security: e.target.value })} options={SECURITY} />
                  </div>
                  {w.security === "none" ? null : typing ? (
                    <div className="pwrow">
                      <TextField
                        label={w.stored ? "New password" : "Password"}
                        type="password"
                        autoComplete="new-password"
                        value={w.password}
                        onChange={(e) => wifiPatch(i, { password: e.target.value })}
                        help={w.stored ? "Leave empty to keep the saved password." : "Forest stores it encrypted and never shows it again."}
                      />
                      {w.stored ? (
                        <Button
                          size="sm"
                          variant="ghost"
                          onClick={() => {
                            wifiPatch(i, { password: "" });
                            setChanging((cur) => {
                              const next = new Set(cur);
                              next.delete(i);
                              return next;
                            });
                          }}
                        >
                          Keep the saved password
                        </Button>
                      ) : null}
                    </div>
                  ) : (
                    <p className="pwsaved">
                      <Icon name="lock" size={16} />
                      <span>Password saved</span>
                      <Button size="sm" variant="ghost" onClick={() => setChanging((cur) => new Set(cur).add(i))}>
                        Change<span className="sr-only"> the password for {w.ssid || `network ${i + 1}`}</span>
                      </Button>
                    </p>
                  )}
                  <div className="row">
                    <CheckField label="Join automatically" checked={w.auto_join} onChange={(e) => wifiPatch(i, { auto_join: e.target.checked })} />
                    <CheckField label="Hidden network" checked={w.hidden} onChange={(e) => wifiPatch(i, { hidden: e.target.checked })} />
                    <span className="toolbar__spacer" />
                    <Button
                      size="sm"
                      variant="ghost"
                      icon="trash"
                      onClick={() => {
                        edit((cur) => ({ ...cur, wifi: cur.wifi.filter((_, j) => j !== i) }));
                        setChanging(new Set());
                      }}
                    >
                      Remove<span className="sr-only"> {w.ssid || `network ${i + 1}`}</span>
                    </Button>
                  </div>
                </div>
              );
            })}
            <Button size="sm" icon="plus" onClick={() => edit((cur) => ({ ...cur, wifi: [...cur.wifi, emptyWifi()] }))}>
              Add a network
            </Button>
          </Section>

          <Section id="apps" title="Apps" caps={caps} setting="apps">
            <AppRows legend="Keep these installed" rows={form.apps.required} onChange={(rows) => sec("apps", { required: rows })} withUrl addLabel="Add a required app" library={library} />
            <p className="muted">
              Apps from the <Link to="/apps">app library</Link> are installed and updated by Forest on iPhone and iPad. Apps by identifier come from the platform's store where it supports that.
            </p>
            <AppRows legend="Never allow these" rows={form.apps.blocked} onChange={(rows) => sec("apps", { blocked: rows })} addLabel="Add a blocked app" />
          </Section>

          <Section id="kiosk" title="Kiosk mode" lead="Lock the device to one app, or to a short list of apps." caps={caps} setting="kiosk" on={form.kiosk.on} onToggle={(v) => sec("kiosk", { on: v })}>
            <CheckField label="Kiosk mode is on" checked={form.kiosk.enabled} onChange={(e) => sec("kiosk", { enabled: e.target.checked })} />
            <AppRows legend="Apps people can use" rows={form.kiosk.apps} onChange={(rows) => sec("kiosk", { apps: rows })} addLabel="Add an app" library={library} />
            <p className="muted">One app is single-app mode. A kiosk app from the library is installed for you; on iPhone and iPad it needs a supervised device.</p>
          </Section>

          <Section id="scripts" title="Scripts" lead="Scripts the device runs on its own to keep something in place. They run with administrator rights." caps={caps} setting="scripts">
            {form.scripts.map((s, i) => (
              <div className="rowitem" key={i}>
                <div className="formgrid formgrid--3">
                  <TextField label="Name" value={s.name} onChange={(e) => scriptPatch(i, { name: e.target.value })} />
                  <SelectField label="Interpreter" value={s.interpreter} onChange={(e) => scriptPatch(i, { interpreter: e.target.value })} options={INTERPRETERS} />
                  <TextField label="Run again every (minutes)" optional type="number" inputMode="numeric" min={0} value={s.interval_minutes} onChange={(e) => scriptPatch(i, { interval_minutes: e.target.value })} help="Empty runs it once each time it changes." />
                </div>
                {s.hidden ? (
                  <p className="pwsaved">
                    <Icon name="lock" size={16} />
                    <span>Script text is hidden for your role.</span>
                  </p>
                ) : (
                  <TextArea label="Script" mono rows={5} value={s.run} onChange={(e) => scriptPatch(i, { run: e.target.value })} />
                )}
                <CheckGroup
                  legend="Run on"
                  help="Leave all unticked to run on every platform that can."
                  values={s.platforms as Platform[]}
                  onChange={(v) => scriptPatch(i, { platforms: v })}
                  options={(["macos", "windows", "linux"] as Platform[]).map((p) => ({ value: p, label: platformLabel(p) }))}
                />
                <Button size="sm" variant="ghost" icon="trash" onClick={() => edit((cur) => ({ ...cur, scripts: cur.scripts.filter((_, j) => j !== i) }))}>
                  Remove<span className="sr-only"> script {s.name || i + 1}</span>
                </Button>
              </div>
            ))}
            <Button size="sm" icon="plus" onClick={() => edit((cur) => ({ ...cur, scripts: [...cur.scripts, emptyScript()] }))}>
              Add a script
            </Button>
          </Section>

          <Section id="custom" title="Advanced" lead="Platform-native payloads for anything the settings above do not cover. They are passed to devices as written.">
            {form.custom.redacted ? (
              <Note tone="info">
                <p>Custom settings are hidden for your role. This policy has some; an administrator can see and change them.</p>
              </Note>
            ) : (
              <>
                <fieldset className="rows">
                  <legend>Apple configuration profiles</legend>
                  <Supports caps={caps} setting="custom.apple_mobileconfig" />
                  {form.custom.apple_mobileconfig.map((text, i) => (
                    <div className="rowitem" key={i}>
                      <TextArea label={`Profile ${i + 1} (.mobileconfig XML)`} mono rows={6} value={text} onChange={(e) => custom({ apple_mobileconfig: form.custom.apple_mobileconfig.map((x, j) => (j === i ? e.target.value : x)) })} />
                      <Button size="sm" variant="ghost" icon="trash" onClick={() => custom({ apple_mobileconfig: form.custom.apple_mobileconfig.filter((_, j) => j !== i) })}>
                        Remove<span className="sr-only"> profile {i + 1}</span>
                      </Button>
                    </div>
                  ))}
                  <div className="row">
                    <Button size="sm" icon="plus" onClick={() => custom({ apple_mobileconfig: [...form.custom.apple_mobileconfig, ""] })}>
                      Paste a profile
                    </Button>
                    <label className="btn btn--secondary btn--sm filebtn">
                      <Icon name="upload" size={16} />
                      <span>Choose a .mobileconfig file</span>
                      <input
                        type="file"
                        accept=".mobileconfig,.xml,application/x-apple-aspen-config"
                        className="sr-only"
                        onChange={(e) => {
                          const file = e.target.files?.[0];
                          e.target.value = "";
                          if (!file) return;
                          void file.text().then((text) => custom({ apple_mobileconfig: [...form.custom.apple_mobileconfig, text] }));
                        }}
                      />
                    </label>
                  </div>
                </fieldset>

                <fieldset className="rows">
                  <legend>Apple declarations</legend>
                  <Supports caps={caps} setting="custom.apple_declarations" />
                  {form.custom.apple_declarations.map((text, i) => (
                    <div className="rowitem" key={i}>
                      <TextArea
                        label={`Declaration ${i + 1} (JSON)`}
                        mono
                        rows={6}
                        value={text}
                        error={fe[`custom.apple_declarations.${i}`]}
                        onChange={(e) => custom({ apple_declarations: form.custom.apple_declarations.map((x, j) => (j === i ? e.target.value : x)) })}
                      />
                      <Button size="sm" variant="ghost" icon="trash" onClick={() => custom({ apple_declarations: form.custom.apple_declarations.filter((_, j) => j !== i) })}>
                        Remove<span className="sr-only"> declaration {i + 1}</span>
                      </Button>
                    </div>
                  ))}
                  <Button size="sm" icon="plus" onClick={() => custom({ apple_declarations: [...form.custom.apple_declarations, ""] })}>
                    Add a declaration
                  </Button>
                </fieldset>

                <fieldset className="rows">
                  <legend>Windows CSP settings</legend>
                  <Supports caps={caps} setting="custom.windows_csp" />
                  {form.custom.windows_csp.map((c, i) => (
                    <div className="rowitem" key={i}>
                      <TextField
                        label="OMA-URI"
                        className="input--mono"
                        value={c.loc_uri}
                        placeholder="./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera"
                        onChange={(e) => custom({ windows_csp: form.custom.windows_csp.map((x, j) => (j === i ? { ...x, loc_uri: e.target.value } : x)) })}
                      />
                      <div className="formgrid formgrid--2">
                        <SelectField label="Type" value={c.format} options={CSP_FORMATS} onChange={(e) => custom({ windows_csp: form.custom.windows_csp.map((x, j) => (j === i ? { ...x, format: e.target.value } : x)) })} />
                        <TextField label="Value" className="input--mono" value={c.data} onChange={(e) => custom({ windows_csp: form.custom.windows_csp.map((x, j) => (j === i ? { ...x, data: e.target.value } : x)) })} />
                      </div>
                      <Button size="sm" variant="ghost" icon="trash" onClick={() => custom({ windows_csp: form.custom.windows_csp.filter((_, j) => j !== i) })}>
                        Remove<span className="sr-only"> setting {i + 1}</span>
                      </Button>
                    </div>
                  ))}
                  <Button size="sm" icon="plus" onClick={() => custom({ windows_csp: [...form.custom.windows_csp, emptyCsp()] })}>
                    Add a CSP setting
                  </Button>
                </fieldset>

                <fieldset className="rows">
                  <legend>Android policy</legend>
                  <Supports caps={caps} setting="custom.android_policy" />
                  <TextArea
                    label="Android Management API policy (JSON)"
                    optional
                    mono
                    rows={6}
                    value={form.custom.android_policy}
                    error={fe["custom.android_policy"]}
                    onChange={(e) => custom({ android_policy: e.target.value })}
                    help="Merged over the policy Forest generates from the settings above."
                  />
                </fieldset>
              </>
            )}
          </Section>
        </fieldset>

        <div className="savebar">
          <p className="savebar__text" aria-live="polite">
            {managed === 0 ? "This policy does not manage anything yet." : `${plural(managed, "setting")} managed`}
            {groupIds.length === 0 ? ". Not assigned to a group." : `, for ${plural(groupIds.length, "group")}.`}
            {dirty ? " Unsaved changes." : ""}
          </p>
          {!isNew ? (
            <Button variant="ghost" icon="trash" blocked={isAdmin ? null : "Only administrators can delete policies"} onClick={() => setDeleting(true)}>
              Delete
            </Button>
          ) : null}
          <Button type="submit" variant="primary" busy={busy} blocked={!isAdmin ? "Only administrators can change policies" : hiddenParts ? "Part of this policy is hidden, so saving would erase it" : null}>
            {isNew ? "Create policy" : "Save changes"}
          </Button>
        </div>
      </form>
    </div>
    </ReadyChannels.Provider>
  );

  return (
    <>
      <PageHeader
        back={{ to: "/policies", label: "Policies" }}
        title={isNew ? "New policy" : name || policy?.name || "Policy"}
        lead={isNew ? "Turn on the settings you want Forest to keep in place. Anything left off is not touched on the device." : policy && !policy.enabled ? "This policy is turned off. It is kept here but not sent to devices." : undefined}
      />
      {isNew || !policy ? (
        settings
      ) : (
        <>
          <Tabs
            label="Policy sections"
            idBase="policy"
            value={tab}
            onChange={setTab}
            tabs={[
              { id: "settings", label: "Settings" },
              { id: "devices", label: "Devices" },
            ]}
          />
          <TabPanel id={tab} idBase="policy">
            {tab === "settings" ? settings : <StatusTab policy={policy} />}
          </TabPanel>
          <ConfirmDialog
            open={deleting}
            onClose={() => setDeleting(false)}
            title={`Delete the policy ${policy.name}?`}
            confirmLabel="Delete policy"
            danger
            onConfirm={async () => {
              await api.deletePolicy(policy.id);
              setDirty(false);
              await qc.invalidateQueries({ queryKey: ["policies"] });
              toast.ok(`Deleted ${policy.name}`);
              void navigate("/policies");
            }}
          >
            <p>Forest stops enforcing its settings and removes them from devices where the platform allows. This cannot be undone.</p>
          </ConfirmDialog>
        </>
      )}
    </>
  );
}
