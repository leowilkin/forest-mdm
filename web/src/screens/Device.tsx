// One device: what it is, what state it is in, and everything you can do to it.
import { useEffect, useState } from "react";
import type { FormEvent } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError, fieldsOf, messageOf } from "../api/client";
import { api } from "../api/endpoints";
import type { ChannelInfo, Device, EnrollmentToken } from "../api/types";
import { arr } from "../api/types";
import { QRCode } from "../guide/QR";
import { canBeOneDevice, connectableChannels } from "../lib/channels";
import { COMMANDS, POLICY_STATUS, actionLabel, channelLabel, commandLabel } from "../lib/labels";
import { formatBytes, formatDateTime, formatDuration, plural, relativeTime } from "../lib/format";
import { platformIcon, platformLabel } from "../lib/platform";
import { settingLabel } from "../policy/settings";
import { roleAllows, useCan, useRole, useTitle } from "../session";
import { ConfirmDialog, Dialog } from "../ui/Dialog";
import { Icon } from "../ui/Icon";
import { Menu } from "../ui/Menu";
import type { MenuItem } from "../ui/Menu";
import { TabPanel, Tabs } from "../ui/Tabs";
import { useToast } from "../ui/Toast";
import { Badge, Button, Card, CopyField, EmptyState, ErrorNote, Facts, Loading, Note, PageHeader, RawDisclosure } from "../ui/core";
import { SelectField, TextArea, TextField } from "../ui/form";
import { MethodList } from "./EnrollPage";
import { NotFound } from "./NotFound";
import { ADMIN_COMMANDS, CommandDialog, CommandList, anyActive } from "./commands";
import { ComplianceBadge, Presence, asRecord, useTeams } from "./shared";

function yesNo(v: boolean | null | undefined, yes = "Yes", no = "No") {
  if (v === null || v === undefined) return null;
  return v ? <Badge tone="ok">{yes}</Badge> : <Badge tone="warn">{no}</Badge>;
}

// ---- edit name, owner, notes ----

function EditDialog({ device, open, onClose }: { device: Device; open: boolean; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [name, setName] = useState(device.name);
  const [personId, setPersonId] = useState(device.person_id ?? "");
  const [teamId, setTeamId] = useState(device.team_id ?? "");
  const [owner, setOwner] = useState(device.assigned_user ?? "");
  const [notes, setNotes] = useState(device.notes ?? "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const people = useQuery({ queryKey: ["people", "all"], queryFn: () => api.people({ limit: 1000 }), enabled: open, staleTime: 15_000 });
  const peopleList = people.data?.items ?? [];
  const teams = useTeams();
  const teamList = teams.data?.items ?? [];

  useEffect(() => {
    if (open) {
      setName(device.name);
      setPersonId(device.person_id ?? "");
      setTeamId(device.team_id ?? "");
      setOwner(device.assigned_user ?? "");
      setNotes(device.notes ?? "");
      setError(null);
    }
  }, [open, device]);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      // Choosing a person or a team replaces the older label; the server clears it.
      const owned = Boolean(personId || teamId);
      await api.updateDevice(device.id, { name: name.trim(), person_id: personId, team_id: teamId, ...(owned ? {} : { assigned_user: owner.trim() }), notes });
      await qc.invalidateQueries({ queryKey: ["devices"] });
      toast.ok("Saved");
      onClose();
    } catch (err) {
      setError(err);
    } finally {
      setBusy(false);
    }
  };
  const fe = fieldsOf(error);

  return (
    <Dialog
      open={open}
      onClose={onClose}
      title="Edit device details"
      onSubmit={(e) => void submit(e)}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            Save
          </Button>
        </>
      }
    >
      <TextField label="Name" value={name} onChange={(e) => setName(e.target.value)} error={fe.name} required help="The name shown in Forest. It does not rename the device itself." />
      <SelectField
        label="Assigned to"
        value={personId}
        onChange={(e) => setPersonId(e.target.value)}
        error={fe.person_id}
        disabled={people.isLoading}
        help={peopleList.length ? "The device follows this person's teams into groups and policies. People do not need a Forest account." : "Nobody to choose yet. Add the people who use your devices under People."}
        options={[{ value: "", label: "Nobody" }, ...peopleList.map((p) => ({ value: p.id, label: p.email ? `${p.name} (${p.email})` : p.name }))]}
      />
      <SelectField
        label="Team"
        value={teamId}
        onChange={(e) => setTeamId(e.target.value)}
        error={fe.team_id}
        disabled={teams.isLoading}
        help={
          teamList.length
            ? "For a shared device nobody owns, such as a lab tablet. A device with a person is already on that person's teams; set this only to add one more."
            : "No teams yet. Create them under People, Teams."
        }
        options={[{ value: "", label: "No team of its own" }, ...teamList.map((t) => ({ value: t.id, label: t.name }))]}
      />
      {!personId && !teamId && device.assigned_user ? (
        <TextField label="Older owner label" optional value={owner} onChange={(e) => setOwner(e.target.value)} error={fe.assigned_user} help="Free text from before people existed. Choose a person or a team above to replace it." />
      ) : null}
      <TextArea label="Notes" optional value={notes} onChange={(e) => setNotes(e.target.value)} error={fe.notes} rows={4} />
      {error && Object.keys(fe).length === 0 ? <ErrorNote error={error} /> : null}
    </Dialog>
  );
}

// ---- another record with the same hardware ----

function SameHardware({ device, otherId }: { device: Device; otherId: string }) {
  const can = useCan();
  const qc = useQueryClient();
  const toast = useToast();
  const [confirm, setConfirm] = useState(false);
  const other = useQuery({ queryKey: ["devices", "one", otherId], queryFn: () => api.device(otherId) });
  const name = other.data?.name ?? "another device record";
  if (other.data && !canBeOneDevice(device, other.data)) {
    // Android is managed one way at a time, so two connected records are never two channels of one device.
    return (
      <Note tone="warning" title="Another record reports the same hardware">
        <p>
          <Link to={`/devices/${otherId}`}>{name}</Link> (managed through {arr(other.data.channels).map((c) => channelLabel(c.channel)).join(" and ")}) has the same serial number or hardware identifier as this device. An{" "}
          {platformLabel(device.platform)} device is managed one way at a time, so these cannot both be connections of one device and Forest does not merge them. If the device was erased and set up again, delete the record it no longer uses.
        </p>
      </Note>
    );
  }
  return (
    <Note tone="warning" title="Another record reports the same hardware">
      <p>
        <Link to={`/devices/${otherId}`}>{name}</Link>
        {other.data ? ` (managed through ${arr(other.data.channels).map((c) => channelLabel(c.channel)).join(" and ") || "nothing right now"})` : ""} has the same serial number or hardware identifier as this device. If
        they are the same machine, merge them so its connections, commands and history live in one place.
      </p>
      <p>
        <Button size="sm" blocked={can("admin")} onClick={() => setConfirm(true)}>
          Merge into this device
        </Button>
      </p>
      <ConfirmDialog
        open={confirm}
        onClose={() => setConfirm(false)}
        title={`Merge ${name} into ${device.name}?`}
        confirmLabel="Merge records"
        onConfirm={async () => {
          await api.mergeDevice(device.id, otherId);
          await qc.invalidateQueries({ queryKey: ["devices"] });
          toast.ok(`Merged into ${device.name}`);
        }}
      >
        <p>
          The connections, commands and history of <strong>{name}</strong> move to <strong>{device.name}</strong>, and the record for {name} is removed. This cannot be undone.
        </p>
      </ConfirmDialog>
    </Note>
  );
}

// ---- connect one more channel to this device ----

function ConnectChannel({ device, channel, open, onClose }: { device: Device; channel: ChannelInfo | null; open: boolean; onClose: () => void }) {
  const [token, setToken] = useState<EnrollmentToken | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const qc = useQueryClient();

  useEffect(() => {
    if (!open) {
      setToken(null);
      setError(null);
    }
  }, [open]);

  const info = useQuery({
    queryKey: ["enroll", token?.secret],
    queryFn: () => api.enrollmentInfo(token!.secret),
    enabled: Boolean(token?.secret),
  });
  const methods = arr(info.data?.methods).filter((m) => m.channel === channel?.id && arr(m.platforms).includes(device.platform as never));

  const create = async () => {
    setBusy(true);
    setError(null);
    try {
      const t = await api.createEnrollmentToken({ name: `${channel?.name ?? "Connection"} for ${device.name}`, device_id: device.id });
      setToken(t);
      await qc.invalidateQueries({ queryKey: ["enrollment-tokens"] });
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };

  if (!channel) return null;
  return (
    <Dialog
      open={open}
      onClose={onClose}
      size="lg"
      title={`Connect ${channel.name} to ${device.name}`}
      footer={
        token ? (
          <Button variant="primary" onClick={onClose}>
            Done
          </Button>
        ) : (
          <>
            <Button onClick={onClose}>Cancel</Button>
            <Button variant="primary" busy={busy} onClick={() => void create()}>
              Create the link
            </Button>
          </>
        )
      }
    >
      {!token ? (
        <>
          <p>{channel.description}</p>
          <p>
            Forest makes a link for <strong>{device.name}</strong> only. Opening it on that device adds {channel.name} to this record instead of creating a second one. The link works once and expires in one day.
          </p>
          {error ? <ErrorNote error={error} /> : null}
        </>
      ) : (
        <>
          <Note tone="warning" title={`Use this link on ${device.name} only`}>
            <p>Whichever device opens it is connected to this record. It works once and expires {relativeTime(token.expires_at)}.</p>
          </Note>
          <CopyField label="Link for this device" value={token.url ?? ""} />
          {token.url ? (
            <div className="gqr">
              <QRCode value={token.url} label={`QR code for the link that connects ${device.name}`} />
              <p className="muted">Scan it with the device's camera if that is easier than typing the link.</p>
            </div>
          ) : null}
          {info.isPending ? <Loading label="Loading the steps" /> : null}
          {info.isError ? <ErrorNote error={info.error} /> : null}
          {methods.length > 0 ? <MethodList methods={methods} /> : info.data ? <p className="muted">Open the link on the device and follow the steps it shows.</p> : null}
        </>
      )}
    </Dialog>
  );
}

// ---- tabs ----

function Overview({ device }: { device: Device }) {
  const f = device.facts ?? {};
  const disk =
    f.disk_total_bytes && f.disk_free_bytes !== undefined
      ? `${formatBytes(f.disk_free_bytes)} free of ${formatBytes(f.disk_total_bytes)}`
      : f.disk_total_bytes
        ? formatBytes(f.disk_total_bytes)
        : null;
  const extra = asRecord(f.extra);
  return (
    <div className="grid2">
      <Card title="Hardware">
        <Facts
          rows={[
            ["Model", [device.manufacturer, device.model].filter(Boolean).join(" ")],
            ["Serial number", device.serial ? <code>{device.serial}</code> : null],
            ["Hardware ID", device.hardware_uuid ? <code>{device.hardware_uuid}</code> : null],
            ["Processor", f.cpu ? `${f.cpu}${f.cpu_cores ? `, ${plural(f.cpu_cores, "core")}` : ""}` : null],
            ["Architecture", f.arch],
            ["Memory", f.memory_bytes ? formatBytes(f.memory_bytes) : null],
            ["Storage", disk],
            ["Battery", f.battery_percent !== undefined && f.battery_percent !== null ? `${f.battery_percent}%` : null],
            ["IMEI", f.imei],
            ["Phone number", f.phone_number],
          ]}
        />
      </Card>
      <Card title="System">
        <Facts
          rows={[
            ["Operating system", [f.os_name || platformLabel(device.platform), device.os_version || f.os_version].filter(Boolean).join(" ")],
            ["Build", f.os_build],
            ["Kernel", f.kernel],
            ["Hostname", f.hostname],
            ["Last signed-in user", f.last_user],
            ["Running for", f.uptime_seconds ? formatDuration(f.uptime_seconds) : null],
            ["Updates waiting", f.updates_pending !== undefined && f.updates_pending !== null ? String(f.updates_pending) : null],
            ["Agent version", f.agent_version],
          ]}
        />
      </Card>
      <Card title="Security">
        <Facts
          rows={[
            ["Disk encryption", yesNo(f.disk_encrypted, "On", "Off")],
            ["Firewall", yesNo(f.firewall_enabled, "On", "Off")],
            ["Passcode", yesNo(f.passcode_set, "Set", "Not set")],
            ["Locks when idle", yesNo(f.screen_lock)],
            ["Automatic updates", yesNo(f.auto_updates, "On", "Off")],
            ["Secure Boot", yesNo(f.secure_boot, "On", "Off")],
            ["Supervised", f.supervised === null || f.supervised === undefined ? null : f.supervised ? "Yes" : "No"],
            ["Integrity", f.rooted === null || f.rooted === undefined ? null : f.rooted ? <Badge tone="bad">Rooted or jailbroken</Badge> : <Badge tone="ok">Intact</Badge>],
          ]}
        />
        {[f.disk_encrypted, f.firewall_enabled, f.passcode_set, f.screen_lock, f.auto_updates, f.secure_boot, f.supervised, f.rooted].every((v) => v === null || v === undefined) ? (
          <p className="muted">This device has not reported its security settings yet.</p>
        ) : null}
      </Card>
      <Card title="Network">
        <Facts
          rows={[
            ["IP addresses", arr(f.ip_addresses).length ? arr(f.ip_addresses).join(", ") : null],
            ["Public IP", f.public_ip],
            ["MAC addresses", arr(f.mac_addresses).length ? <code>{arr(f.mac_addresses).join(", ")}</code> : null],
          ]}
        />
        {!arr(f.ip_addresses).length && !f.public_ip && !arr(f.mac_addresses).length ? <p className="muted">No network details reported yet.</p> : null}
      </Card>
      <Card title="Management">
        <Facts
          rows={[
            ["Assigned to", device.person ? <Link to={`/people/${device.person.id}`}>{device.person.email ? `${device.person.name} (${device.person.email})` : device.person.name}</Link> : device.team ? null : device.assigned_user],
            ["Team", device.team ? <Link to={`/people/teams/${device.team.id}`}>{device.team.name}</Link> : null],
            ["Enrolled", device.enrolled_at ? formatDateTime(device.enrolled_at) : null],
            ["Last seen", device.last_seen_at ? formatDateTime(device.last_seen_at) : "Never"],
            ["First recorded", formatDateTime(device.created_at)],
          ]}
        />
        <ul className="chanlist">
          {arr(device.channels).map((c) => (
            <li key={c.channel}>
              <Icon name="link" size={16} />
              <span>
                <strong>{channelLabel(c.channel)}</strong>
                <span className="muted"> connected {relativeTime(c.enrolled_at)}, last heard from {c.last_seen_at ? relativeTime(c.last_seen_at) : "never"}</span>
              </span>
            </li>
          ))}
        </ul>
        {arr(device.channels).length === 0 ? <p className="muted">Not connected through any channel, so Forest cannot manage it right now.</p> : null}
      </Card>
      <Card title="Notes">{device.notes ? <p className="prewrap">{device.notes}</p> : <p className="muted">No notes. Use Edit details to add some.</p>}</Card>
      {extra && Object.keys(extra).length > 0 ? (
        <Card title="More details" className="grid2__wide">
          <RawDisclosure data={extra} label="View everything else the device reported" />
        </Card>
      ) : null}
    </div>
  );
}

function SoftwareTab({ device }: { device: Device }) {
  const [q, setQ] = useState("");
  const sw = useQuery({ queryKey: ["devices", "software", device.id], queryFn: () => api.deviceSoftware(device.id) });
  if (sw.isPending) return <Loading label="Loading software" />;
  if (sw.isError) return <ErrorNote error={sw.error} retry={() => void sw.refetch()} />;
  const term = q.trim().toLowerCase();
  const rows = sw.data.items.filter((s) => !term || s.name.toLowerCase().includes(term) || (s.vendor ?? "").toLowerCase().includes(term));
  if (sw.data.items.length === 0) {
    return (
      <EmptyState icon="box" title="No software reported yet">
        <p>The list fills in after the device's next inventory. Use Refresh inventory to ask for it now.</p>
      </EmptyState>
    );
  }
  return (
    <>
      <div className="toolbar">
        <div className="toolbar__search">
          <Icon name="search" size={16} />
          <input className="input" type="search" placeholder="Filter software" aria-label="Filter software" value={q} onChange={(e) => setQ(e.target.value)} />
        </div>
        <span className="muted">
          {rows.length === sw.data.items.length ? plural(rows.length, "title") : `${rows.length} of ${plural(sw.data.items.length, "title")}`}
        </span>
      </div>
      <Card flush>
        <div className="tablewrap">
          <table className="table">
            <caption className="sr-only">Software installed on {device.name}</caption>
            <thead>
              <tr>
                <th scope="col">Name</th>
                <th scope="col">Version</th>
                <th scope="col" className="col-md">
                  Publisher
                </th>
                <th scope="col" className="col-md">
                  Installed from
                </th>
              </tr>
            </thead>
            <tbody>
              {rows.map((s, i) => (
                <tr key={`${s.name}-${s.version}-${i}`}>
                  <td>
                    <Link className="table__main" to={`/software?q=${encodeURIComponent(s.name)}`}>
                      {s.name}
                    </Link>
                  </td>
                  <td>{s.version || <span className="muted">Unknown</span>}</td>
                  <td className="col-md">{s.vendor}</td>
                  <td className="col-md">{s.source}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {rows.length === 0 ? <p className="card__empty muted">Nothing matches “{q}”.</p> : null}
      </Card>
    </>
  );
}

function PoliciesTab({ device }: { device: Device }) {
  const comp = useQuery({ queryKey: ["devices", "compliance", device.id], queryFn: () => api.deviceCompliance(device.id), refetchInterval: 10_000 });
  const policies = useQuery({ queryKey: ["policies"], queryFn: api.policies });
  if (comp.isPending) return <Loading label="Loading policies" />;
  if (comp.isError) return <ErrorNote error={comp.error} retry={() => void comp.refetch()} />;
  const names = new Map((policies.data?.items ?? []).map((p) => [p.id, p.name]));
  const issues = arr(comp.data.issues);
  const statuses = arr(comp.data.policies);
  return (
    <div className="stack stack--lg">
      <Card title="Compliance" actions={<ComplianceBadge compliant={comp.data.compliant} />}>
        {issues.length > 0 ? (
          <ul className="issues">
            {issues.map((it, i) => (
              <li key={i}>
                <Icon name="warning" size={16} />
                <div>
                  <p>{it.message}</p>
                  <p className="muted">
                    {it.setting ? `${settingLabel(it.setting)}, required by ` : "Required by "}
                    <Link to={`/policies/${it.policy_id}`}>{it.policy_name || "a policy"}</Link>
                  </p>
                </div>
              </li>
            ))}
          </ul>
        ) : comp.data.compliant === true ? (
          <p>This device meets every policy assigned to it.</p>
        ) : (
          <p className="muted">{statuses.length === 0 ? "No policy is assigned to this device, so there is nothing to check it against." : "Waiting for the device to report on its policies."}</p>
        )}
      </Card>
      <Card title="Assigned policies" flush>
        {statuses.length === 0 ? (
          <p className="card__empty muted">
            No policy reaches this device. Assign a policy to a group it belongs to under <Link to="/policies">Policies</Link>.
          </p>
        ) : (
          <div className="tablewrap">
            <table className="table">
              <caption className="sr-only">Policies assigned to {device.name}</caption>
              <thead>
                <tr>
                  <th scope="col">Policy</th>
                  <th scope="col">Status</th>
                  <th scope="col" className="col-md">
                    Delivered through
                  </th>
                  <th scope="col" className="col-md">
                    Updated
                  </th>
                </tr>
              </thead>
              <tbody>
                {statuses.map((s) => {
                  const st = POLICY_STATUS[s.status] ?? { label: s.status, tone: "muted" as const };
                  return (
                    <tr key={`${s.policy_id}-${s.channel}`}>
                      <td>
                        <Link className="table__main" to={`/policies/${s.policy_id}`}>
                          {names.get(s.policy_id) ?? "Policy"}
                        </Link>
                        {s.detail ? <div className="table__sub">{s.detail}</div> : null}
                      </td>
                      <td>
                        <Badge tone={st.tone}>{st.label}</Badge>
                      </td>
                      <td className="col-md">{channelLabel(s.channel)}</td>
                      <td className="col-md">{relativeTime(s.updated_at)}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </Card>
    </div>
  );
}

function CommandsTab({ device }: { device: Device }) {
  const cmds = useQuery({
    queryKey: ["commands", "device", device.id],
    queryFn: () => api.commands({ device_id: device.id, limit: 50 }),
    refetchInterval: (q) => (anyActive(q.state.data?.items) ? 2000 : 15_000),
  });
  if (cmds.isPending) return <Loading label="Loading commands" />;
  if (cmds.isError) return <ErrorNote error={cmds.error} retry={() => void cmds.refetch()} />;
  if (cmds.data.items.length === 0) {
    return (
      <EmptyState icon="terminal" title="No commands sent yet">
        <p>Use the actions at the top of this page to lock, restart, message or run a script on this device. Results appear here as they come in.</p>
      </EmptyState>
    );
  }
  return (
    <>
      <CommandList commands={cmds.data.items} openFirst />
      {cmds.data.total > cmds.data.items.length ? (
        <p className="muted">
          Showing the latest {cmds.data.items.length} of {cmds.data.total}. <Link to={`/commands?device=${device.id}`}>See all of them</Link>.
        </p>
      ) : null}
    </>
  );
}

function ActivityTab({ device }: { device: Device }) {
  const role = useRole();
  const isAdmin = roleAllows(role, "admin");
  const log = useQuery({ queryKey: ["audit", "target", device.id], queryFn: () => api.audit({ target_id: device.id, limit: 50 }), enabled: isAdmin });
  if (!isAdmin) {
    return (
      <Note tone="info">
        <p>The activity log is kept for administrators. The Commands tab shows everything that was sent to this device.</p>
      </Note>
    );
  }
  if (log.isPending) return <Loading label="Loading activity" />;
  if (log.isError) return <ErrorNote error={log.error} retry={() => void log.refetch()} />;
  if (log.data.items.length === 0) {
    return (
      <EmptyState icon="clock" title="Nothing recorded yet">
        <p>Changes people make to this device and commands sent to it are listed here.</p>
      </EmptyState>
    );
  }
  return (
    <Card flush>
      <ul className="timeline">
        {log.data.items.map((e) => {
          const detail = asRecord(e.detail);
          const cmdType = detail && typeof detail.type === "string" ? detail.type : null;
          return (
            <li key={e.id}>
              <span className="timeline__dot" aria-hidden="true" />
              <div>
                <p>
                  <strong>{actionLabel(e.action)}</strong>
                  {cmdType ? `: ${commandLabel(cmdType)}` : ""}
                </p>
                <p className="muted">
                  {e.actor_name || (e.actor_type === "device" ? "The device" : e.actor_type === "system" ? "Forest" : "Someone")}, <span title={formatDateTime(e.at)}>{relativeTime(e.at)}</span>
                </p>
              </div>
            </li>
          );
        })}
      </ul>
    </Card>
  );
}

// ---- page ----

const TAB_IDS = ["overview", "software", "policies", "commands", "activity"];

export function DevicePage() {
  const { id = "" } = useParams();
  const [params, setParams] = useSearchParams();
  const navigate = useNavigate();
  const can = useCan();
  const role = useRole();
  const qc = useQueryClient();
  const toast = useToast();
  const isAdmin = roleAllows(role, "admin");

  const q = useQuery({
    queryKey: ["devices", "one", id],
    queryFn: () => api.device(id),
    refetchInterval: 10_000,
    retry: (n, e) => !(e instanceof ApiError && e.status === 404) && n < 2,
  });
  const channels = useQuery({ queryKey: ["channels"], queryFn: api.channels, staleTime: 60_000 });
  const cmdCount = useQuery({ queryKey: ["commands", "device", id, "count"], queryFn: () => api.commands({ device_id: id, limit: 1 }), enabled: q.isSuccess });

  const [command, setCommand] = useState<string | null>(null);
  const [editing, setEditing] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [connect, setConnect] = useState<ChannelInfo | null>(null);
  const device = q.data;
  useTitle(device?.name ?? "Device");

  if (q.isPending) return <Loading label="Loading device" />;
  if (q.isError) {
    if (q.error instanceof ApiError && q.error.status === 404) return <NotFound what="device" />;
    return <ErrorNote error={q.error} retry={() => void q.refetch()} />;
  }
  if (!device) return null;

  const tab = TAB_IDS.includes(params.get("tab") ?? "") ? (params.get("tab") as string) : "overview";
  const setTab = (t: string) => setParams(t === "overview" ? {} : { tab: t }, { replace: true });

  const supported = arr(device.supported_commands);
  const enrolled = device.status === "enrolled";
  // Operators run saved scripts; the other commands in ADMIN_COMMANDS are for administrators only.
  const visible = supported.filter((c) => isAdmin || !ADMIN_COMMANDS.has(c) || c === "run_script");
  const need = (c: string) => (ADMIN_COMMANDS.has(c) && c !== "run_script" ? can("admin") : can("operator"));
  const quick = ["refresh", "lock", "message"].filter((c) => visible.includes(c));
  const rest = visible.filter((c) => !quick.includes(c));

  const menu: MenuItem[] = [
    ...rest.map((c) => ({ id: c, label: commandLabel(c), icon: COMMANDS[c]?.icon, danger: COMMANDS[c]?.danger, blocked: need(c), onSelect: () => setCommand(c) })),
    { id: "edit", label: "Edit details", icon: "edit" as const, blocked: can("operator"), onSelect: () => setEditing(true) },
    ...(isAdmin ? [{ id: "delete", label: "Delete this record", icon: "trash" as const, danger: true, onSelect: () => setDeleting(true) }] : []),
  ];

  const missing = connectableChannels(device, channels.data?.items ?? []);

  return (
    <>
      <PageHeader
        back={{ to: "/devices", label: "Devices" }}
        title={
          <span className="devtitle">
            <span className="devtitle__icon" aria-hidden="true">
              <Icon name={platformIcon(device.platform)} size={24} />
            </span>
            {device.name}
          </span>
        }
        lead={
          <span className="devmeta">
            <Presence device={device} />
            {enrolled ? <ComplianceBadge compliant={device.compliant} /> : null}
            <span>{[platformLabel(device.platform), device.os_version].filter(Boolean).join(" ")}</span>
            {device.model ? <span>{device.model}</span> : null}
            {device.assigned_user ? <span>Used by {device.assigned_user}</span> : null}
          </span>
        }
        actions={
          <>
            {quick.map((c) => (
              <Button key={c} icon={COMMANDS[c]?.icon} blocked={need(c)} onClick={() => setCommand(c)}>
                {commandLabel(c)}
              </Button>
            ))}
            <Menu label="More actions" icon="more" items={menu} />
          </>
        }
      />

      <div className="stack">
        {arr(device.same_hardware).map((other) => (
          <SameHardware key={other} device={device} otherId={other} />
        ))}
        {!enrolled ? (
          <Note tone="info" title={device.status === "pending" ? "Waiting for approval" : "This device is no longer managed"}>
            <p>
              {device.status === "pending"
                ? "The device has asked to enroll and is waiting. It cannot receive commands or policies yet."
                : "It was unenrolled, so it cannot receive commands or policies. Its record and history are kept. To manage it again, enroll it again with an enrollment link."}
            </p>
          </Note>
        ) : supported.length === 0 ? (
          <Note tone="info">
            <p>The way this device is connected does not accept commands.</p>
          </Note>
        ) : null}
        {enrolled && isAdmin && missing.length > 0 ? (
          <div className="connect">
            <div>
              <p className="connect__title">More ways to manage this device</p>
              <p className="muted">
                {missing.length === 1 ? `${missing[0].name} can also manage ${platformLabel(device.platform)} devices.` : `${missing.map((c) => c.name).join(" and ")} can also manage ${platformLabel(device.platform)} devices.`} Connecting
                one adds to what Forest can do here; nothing is taken away.
              </p>
            </div>
            <div className="connect__btns">
              {missing.map((c) => (
                <Button key={c.id} icon="link" onClick={() => setConnect(c)}>
                  Connect {c.name}
                </Button>
              ))}
            </div>
          </div>
        ) : null}
      </div>

      <Tabs
        label="Device sections"
        idBase="device"
        value={tab}
        onChange={setTab}
        tabs={[
          { id: "overview", label: "Overview" },
          { id: "software", label: "Software" },
          { id: "policies", label: "Policies and compliance" },
          { id: "commands", label: "Commands", count: cmdCount.data?.total || undefined },
          { id: "activity", label: "Activity" },
        ]}
      />
      <TabPanel id={tab} idBase="device">
        {tab === "overview" ? <Overview device={device} /> : null}
        {tab === "software" ? <SoftwareTab device={device} /> : null}
        {tab === "policies" ? <PoliciesTab device={device} /> : null}
        {tab === "commands" ? <CommandsTab device={device} /> : null}
        {tab === "activity" ? <ActivityTab device={device} /> : null}
      </TabPanel>

      <CommandDialog
        type={command}
        devices={[device]}
        onClose={() => {
          setCommand(null);
          void qc.invalidateQueries({ queryKey: ["devices", "one", id] });
        }}
      />
      <EditDialog device={device} open={editing} onClose={() => setEditing(false)} />
      <ConnectChannel device={device} channel={connect} open={connect !== null} onClose={() => setConnect(null)} />
      <ConfirmDialog
        open={deleting}
        onClose={() => setDeleting(false)}
        title={`Delete the record for ${device.name}?`}
        confirmLabel="Delete record"
        danger
        onConfirm={async () => {
          try {
            await api.deleteDevice(device.id);
          } catch (e) {
            throw new Error(messageOf(e), { cause: e });
          }
          toast.ok(`Deleted ${device.name}`);
          await qc.invalidateQueries({ queryKey: ["devices"] });
          void navigate("/devices");
        }}
      >
        <p>
          Forest forgets <strong>{device.name}</strong>: its details, software list, command history and policy results are removed. This cannot be undone.
        </p>
        {enrolled ? (
          <p>
            Deleting the record does not remove management from the device itself. If it is still in use, choose Unenroll first, or it may enroll again as a new record.
          </p>
        ) : null}
      </ConfirmDialog>
    </>
  );
}
