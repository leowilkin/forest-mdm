// People and teams: who devices belong to. A person here is not a console
// account: they never sign in to Forest, they own devices.
import { useEffect, useState } from "react";
import type { FormEvent, ReactNode } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { keepPreviousData, useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError, fieldsOf } from "../api/client";
import { api } from "../api/endpoints";
import type { Device, OwnerLabel, Person, Team } from "../api/types";
import { arr } from "../api/types";
import { plural } from "../lib/format";
import { platformLabel } from "../lib/platform";
import { useCan, useDebounced, useTitle } from "../session";
import { ConfirmDialog, Dialog } from "../ui/Dialog";
import { Icon } from "../ui/Icon";
import { Tabs } from "../ui/Tabs";
import { useToast } from "../ui/Toast";
import { Badge, Button, Card, EmptyState, ErrorNote, Loading, PageHeader, Pagination, cx } from "../ui/core";
import { CheckGroup, TextField } from "../ui/form";
import { NotFound } from "./NotFound";
import { ComplianceBadge, DeviceName, DevicePicker, Presence, useGroups, useTeams } from "./shared";

const LIMIT = 25;

const notFoundRetry = (n: number, e: unknown) => !(e instanceof ApiError && e.status === 404) && n < 2;

function SectionTabs({ value }: { value: "people" | "teams" }) {
  const navigate = useNavigate();
  return (
    <Tabs
      label="People and teams"
      idBase="people"
      value={value}
      onChange={(t) => void navigate(t === "teams" ? "/people/teams" : "/people")}
      tabs={[
        { id: "people", label: "People" },
        { id: "teams", label: "Teams" },
      ]}
    />
  );
}

function personLabel(p: { name: string; email?: string | null }): string {
  return p.email && p.email !== p.name ? `${p.name} (${p.email})` : p.name;
}

/** Invalidate everything a change to people, teams or assignments can affect. */
function useReload() {
  const qc = useQueryClient();
  return () =>
    Promise.all([
      qc.invalidateQueries({ queryKey: ["people"] }),
      qc.invalidateQueries({ queryKey: ["teams"] }),
      qc.invalidateQueries({ queryKey: ["devices"] }),
      qc.invalidateQueries({ queryKey: ["groups"] }),
    ]);
}

// ---- a table of devices, shared by the person and team pages ----

interface DeviceColumn {
  header: string;
  cell: (d: Device) => ReactNode;
}

/** Devices with their compliance and presence, plus one optional column and a per-row action. */
function DeviceTable({ caption, items, column, action }: { caption: string; items: Device[]; column?: DeviceColumn; action?: (d: Device) => ReactNode }) {
  return (
    <div className="tablewrap">
      <table className="table">
        <caption className="sr-only">{caption}</caption>
        <thead>
          <tr>
            <th scope="col">Name</th>
            {column ? (
              <th scope="col" className="col-md">
                {column.header}
              </th>
            ) : null}
            <th scope="col" className="col-md">
              Compliance
            </th>
            <th scope="col">Last seen</th>
            {action ? (
              <th scope="col" className="table__actions">
                <span className="sr-only">Actions</span>
              </th>
            ) : null}
          </tr>
        </thead>
        <tbody>
          {items.map((d) => (
            <tr key={d.id}>
              <td>
                <DeviceName device={d} />
                <div className="table__sub">{[platformLabel(d.platform), d.os_version].filter(Boolean).join(" ")}</div>
              </td>
              {column ? <td className="col-md">{column.cell(d)}</td> : null}
              <td className="col-md">{d.status === "enrolled" ? <ComplianceBadge compliant={d.compliant} /> : null}</td>
              <td>
                <Presence device={d} />
              </td>
              {action ? <td className="table__actions">{action(d)}</td> : null}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

// ---- dialogs ----

function PersonDialog({ open, onClose, person }: { open: boolean; onClose: (saved?: Person) => void; person?: Person }) {
  const toast = useToast();
  const reload = useReload();
  const teams = useTeams();
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [externalId, setExternalId] = useState("");
  const [teamIds, setTeamIds] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);

  useEffect(() => {
    if (open) {
      setName(person?.name ?? "");
      setEmail(person?.email ?? "");
      setExternalId(person?.external_id ?? "");
      setTeamIds(arr(person?.team_ids));
      setError(null);
    }
  }, [open, person]);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      const body = { name: name.trim(), email: email.trim(), external_id: externalId.trim(), team_ids: teamIds };
      const saved = person ? await api.updatePerson(person.id, body) : await api.createPerson(body);
      await reload();
      toast.ok(person ? "Saved" : `Added ${saved.name}`);
      onClose(saved);
    } catch (err) {
      setError(err);
    } finally {
      setBusy(false);
    }
  };
  const fe = fieldsOf(error);
  const teamOptions = (teams.data?.items ?? []).map((t) => ({ value: t.id, label: t.name }));

  return (
    <Dialog
      open={open}
      onClose={() => onClose()}
      title={person ? `Edit ${person.name}` : "Add a person"}
      onSubmit={(e) => void submit(e)}
      footer={
        <>
          <Button onClick={() => onClose()}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            {person ? "Save" : "Add person"}
          </Button>
        </>
      }
    >
      {person ? null : <p className="muted">Someone devices can be assigned to. They do not get a Forest account and cannot sign in here.</p>}
      <TextField label="Name" value={name} onChange={(e) => setName(e.target.value)} error={fe.name} required autoFocus />
      <TextField label="Email" optional type="email" value={email} onChange={(e) => setEmail(e.target.value)} error={fe.email} help="Used to tell people apart. Forest does not send email to it." />
      <TextField label="ID in another directory" optional value={externalId} onChange={(e) => setExternalId(e.target.value)} error={fe.external_id} help="For example an employee number. Leave empty if you have none." />
      {teamOptions.length ? (
        <CheckGroup legend="Teams" values={teamIds} onChange={setTeamIds} options={teamOptions} />
      ) : (
        <p className="field__help">
          No teams yet. Create them under <Link to="/people/teams">Teams</Link>.
        </p>
      )}
      {error && Object.keys(fe).length === 0 ? <ErrorNote error={error} /> : null}
    </Dialog>
  );
}

function TeamDialog({ open, onClose, team }: { open: boolean; onClose: (saved?: Team) => void; team?: Team }) {
  const toast = useToast();
  const reload = useReload();
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);

  useEffect(() => {
    if (open) {
      setName(team?.name ?? "");
      setDescription(team?.description ?? "");
      setError(null);
    }
  }, [open, team]);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      const body = { name: name.trim(), description: description.trim() };
      const saved = team ? await api.updateTeam(team.id, body) : await api.createTeam(body);
      await reload();
      toast.ok(team ? "Saved" : `Created ${saved.name}`);
      onClose(saved);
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
      onClose={() => onClose()}
      title={team ? `Edit ${team.name}` : "New team"}
      onSubmit={(e) => void submit(e)}
      footer={
        <>
          <Button onClick={() => onClose()}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            {team ? "Save" : "Create team"}
          </Button>
        </>
      }
    >
      <TextField label="Name" value={name} onChange={(e) => setName(e.target.value)} error={fe.name} required autoFocus />
      <TextField label="Description" optional value={description} onChange={(e) => setDescription(e.target.value)} error={fe.description} />
      {error && Object.keys(fe).length === 0 ? <ErrorNote error={error} /> : null}
    </Dialog>
  );
}

/** Choose people by searching, for putting them on a team. */
function PersonPicker({ open, onClose, title, confirmLabel, onConfirm, exclude }: { open: boolean; onClose: () => void; title: string; confirmLabel: string; onConfirm: (ids: string[]) => Promise<unknown>; exclude: Set<string> }) {
  const [q, setQ] = useState("");
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const term = useDebounced(q.trim(), 200);
  const list = useQuery({ queryKey: ["people", "picker", term], queryFn: () => api.people({ search: term, limit: 50 }), enabled: open, placeholderData: (prev) => prev });
  const items = (list.data?.items ?? []).filter((p) => !exclude.has(p.id));

  const toggle = (id: string) =>
    setPicked((cur) => {
      const next = new Set(cur);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  const close = () => {
    setPicked(new Set());
    setQ("");
    setError(null);
    onClose();
  };

  return (
    <Dialog
      open={open}
      onClose={close}
      title={title}
      footer={
        <>
          <span className="dialog__count muted">{picked.size} selected</span>
          <Button onClick={close}>Cancel</Button>
          <Button
            variant="primary"
            busy={busy}
            blocked={picked.size === 0 ? "Choose at least one person" : null}
            onClick={() => {
              setBusy(true);
              setError(null);
              onConfirm([...picked]).then(
                () => {
                  setBusy(false);
                  close();
                },
                (e: unknown) => {
                  setBusy(false);
                  setError(e);
                },
              );
            }}
          >
            {confirmLabel}
          </Button>
        </>
      }
    >
      <div className="toolbar__search">
        <Icon name="search" size={16} />
        <input className="input" type="search" placeholder="Search by name or email" aria-label="Search people" value={q} onChange={(e) => setQ(e.target.value)} autoFocus />
      </div>
      {list.isPending ? <Loading label="Loading people" /> : null}
      {list.isError ? <ErrorNote error={list.error} retry={() => void list.refetch()} /> : null}
      {list.data && items.length === 0 ? (
        <p className="muted">
          {term ? `Nobody matches “${term}”.` : "Everyone is already on this team, or nobody has been added yet."} Add people under <Link to="/people">People</Link>.
        </p>
      ) : null}
      <ul className="picklist">
        {items.map((p) => (
          <li key={p.id}>
            <label className={cx("pickrow", picked.has(p.id) && "pickrow--on")}>
              <input type="checkbox" className="check" checked={picked.has(p.id)} onChange={() => toggle(p.id)} />
              <Icon name="user" />
              <span className="pickrow__name">{p.name}</span>
              <span className="pickrow__hint">{[p.email, plural(p.device_count, "device")].filter(Boolean).join(", ")}</span>
            </label>
          </li>
        ))}
      </ul>
      {error ? <ErrorNote error={error} /> : null}
    </Dialog>
  );
}

// ---- older owner labels waiting for a person ----

function LabelRow({ label, people, teams }: { label: OwnerLabel; people: Person[]; teams: Team[] }) {
  const can = useCan();
  const toast = useToast();
  const reload = useReload();
  // "p:<id>" for a person, "t:<id>" for a team.
  const [target, setTarget] = useState("");
  const [busy, setBusy] = useState(false);
  const assign = async () => {
    const [kind, targetId] = [target.slice(0, 1), target.slice(2)];
    setBusy(true);
    try {
      const res = await api.assignLabel(label.label, kind === "t" ? { team_id: targetId } : { person_id: targetId });
      const who = kind === "t" ? `the team ${teams.find((t) => t.id === targetId)?.name ?? ""}` : (people.find((p) => p.id === targetId)?.name ?? "them");
      toast.ok(`Assigned ${plural(res.devices, "device")} to ${who}`);
      await reload();
    } catch (e) {
      toast.error(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <tr>
      <td>
        <span className="table__main">{label.label}</span>
        <div className="table__sub">{plural(label.device_count, "device")}</div>
      </td>
      <td>
        <select className="input input--select" aria-label={`Assign ${label.label} to`} value={target} onChange={(e) => setTarget(e.target.value)}>
          <option value="">Choose a person or team</option>
          {people.length ? (
            <optgroup label="People">
              {people.map((p) => (
                <option key={p.id} value={`p:${p.id}`}>
                  {personLabel(p)}
                </option>
              ))}
            </optgroup>
          ) : null}
          {teams.length ? (
            <optgroup label="Teams, for shared devices nobody owns">
              {teams.map((t) => (
                <option key={t.id} value={`t:${t.id}`}>
                  {t.name}
                </option>
              ))}
            </optgroup>
          ) : null}
        </select>
      </td>
      <td className="table__actions">
        <Button size="sm" busy={busy} blocked={can("operator") ?? (target ? null : "Choose a person or team first")} onClick={() => void assign()}>
          Assign
        </Button>
      </td>
    </tr>
  );
}

function UnmatchedLabels() {
  const labels = useQuery({ queryKey: ["people", "labels"], queryFn: api.unmatchedLabels });
  const people = useQuery({ queryKey: ["people", "all"], queryFn: () => api.people({ limit: 1000 }) });
  const teams = useTeams();
  const items = labels.data?.items ?? [];
  if (!labels.data || items.length === 0) return null;
  return (
    <Card title="Owner labels to sort out" flush>
      <p className="card__empty muted">
        Before people existed, a device's owner was free text. Labels that were email addresses became people automatically. Forest does not guess who these mean: give each to a person, or to a team if the devices are shared and nobody owns them.
      </p>
      <div className="tablewrap">
        <table className="table">
          <caption className="sr-only">Owner labels not linked to a person or team</caption>
          <thead>
            <tr>
              <th scope="col">Label</th>
              <th scope="col">Assign its devices to</th>
              <th scope="col" className="table__actions">
                <span className="sr-only">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {items.map((l) => (
              <LabelRow key={l.label} label={l} people={people.data?.items ?? []} teams={teams.data?.items ?? []} />
            ))}
          </tbody>
        </table>
      </div>
    </Card>
  );
}

// ---- people ----

export function PeoplePage() {
  useTitle("People");
  const can = useCan();
  const navigate = useNavigate();
  const teams = useTeams();
  const [search, setSearch] = useState("");
  const [teamId, setTeamId] = useState("");
  const [offset, setOffset] = useState(0);
  const [creating, setCreating] = useState(false);
  const term = useDebounced(search.trim(), 250);
  useEffect(() => setOffset(0), [term, teamId]);
  const list = useQuery({
    queryKey: ["people", "list", term, teamId, offset],
    queryFn: () => api.people({ search: term || undefined, team_id: teamId || undefined, limit: LIMIT, offset }),
    placeholderData: keepPreviousData,
  });
  const teamNames = new Map((teams.data?.items ?? []).map((t) => [t.id, t.name]));
  const items = list.data?.items ?? [];
  const filtered = Boolean(term || teamId);

  return (
    <>
      <PageHeader
        title="People"
        lead="The people your devices are assigned to. They do not need a Forest account and never sign in here; accounts for this console are under Settings, Console access."
        actions={
          <Button variant="primary" icon="plus" blocked={can("operator")} onClick={() => setCreating(true)}>
            Add a person
          </Button>
        }
      />
      <SectionTabs value="people" />
      <div className="stack stack--lg">
        <UnmatchedLabels />
        <div className="toolbar" role="search">
          <div className="toolbar__search">
            <Icon name="search" size={16} />
            <input className="input" type="search" placeholder="Search by name, email or directory ID" aria-label="Search people" value={search} onChange={(e) => setSearch(e.target.value)} />
          </div>
          {(teams.data?.items ?? []).length ? (
            <select className="input input--select" aria-label="Team" value={teamId} onChange={(e) => setTeamId(e.target.value)}>
              <option value="">All teams</option>
              {(teams.data?.items ?? []).map((t) => (
                <option key={t.id} value={t.id}>
                  {t.name}
                </option>
              ))}
            </select>
          ) : null}
        </div>
        {list.isPending ? <Loading label="Loading people" /> : null}
        {list.isError ? <ErrorNote error={list.error} retry={() => void list.refetch()} /> : null}
        {list.data && items.length === 0 ? (
          filtered ? (
            <p className="muted">Nobody matches. Try another search or team.</p>
          ) : (
            <EmptyState icon="user" title="No people yet">
              <p>Add the people who use your devices, then assign each device to its person. Put people on teams to give a whole team's devices a policy through a group.</p>
            </EmptyState>
          )
        ) : null}
        {items.length > 0 ? (
          <Card flush>
            <div className="tablewrap">
              <table className="table">
                <caption className="sr-only">People</caption>
                <thead>
                  <tr>
                    <th scope="col">Name</th>
                    <th scope="col" className="col-md">
                      Teams
                    </th>
                    <th scope="col">Devices</th>
                  </tr>
                </thead>
                <tbody>
                  {items.map((p) => (
                    <tr key={p.id}>
                      <td>
                        <Link className="table__main" to={`/people/${p.id}`}>
                          {p.name}
                        </Link>
                        {p.email ? <div className="table__sub">{p.email}</div> : null}
                      </td>
                      <td className="col-md">
                        {arr(p.team_ids).length ? (
                          arr(p.team_ids)
                            .map((t) => teamNames.get(t) ?? "")
                            .filter(Boolean)
                            .join(", ")
                        ) : (
                          <span className="muted">None</span>
                        )}
                      </td>
                      <td>{plural(p.device_count, "device")}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            <Pagination total={list.data?.total ?? 0} limit={LIMIT} offset={offset} onChange={setOffset} noun="person" />
          </Card>
        ) : null}
      </div>
      <PersonDialog
        open={creating}
        onClose={(p) => {
          setCreating(false);
          if (p) void navigate(`/people/${p.id}`);
        }}
      />
    </>
  );
}

export function PersonPage() {
  const { id = "" } = useParams();
  const can = useCan();
  const toast = useToast();
  const reload = useReload();
  const navigate = useNavigate();
  const teams = useTeams();
  const [offset, setOffset] = useState(0);
  const [editing, setEditing] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [assigning, setAssigning] = useState(false);

  const q = useQuery({ queryKey: ["people", "one", id], queryFn: () => api.person(id), retry: notFoundRetry });
  const devices = useQuery({
    queryKey: ["devices", "person", id, offset],
    queryFn: () => api.devices({ person_id: id, limit: LIMIT, offset, sort: "name" }),
    placeholderData: keepPreviousData,
    enabled: q.isSuccess,
  });
  const person = q.data;
  useTitle(person?.name ?? "Person");

  if (q.isPending) return <Loading label="Loading person" />;
  if (q.isError) {
    if (q.error instanceof ApiError && q.error.status === 404) return <NotFound what="person" />;
    return <ErrorNote error={q.error} retry={() => void q.refetch()} />;
  }
  if (!person) return null;

  const items = devices.data?.items ?? [];
  const personTeams = (teams.data?.items ?? []).filter((t) => arr(person.team_ids).includes(t.id));

  const unassign = async (d: Device) => {
    try {
      await api.updateDevice(d.id, { person_id: "" });
      toast.ok(`${d.name} is assigned to nobody now`);
      await reload();
    } catch (e) {
      toast.error(e);
    }
  };

  return (
    <>
      <PageHeader
        back={{ to: "/people", label: "People" }}
        title={person.name}
        lead={[person.email, person.external_id ? `Directory ID ${person.external_id}` : ""].filter(Boolean).join(" · ") || undefined}
        actions={
          <>
            <Button icon="edit" blocked={can("operator")} onClick={() => setEditing(true)}>
              Edit
            </Button>
            <Button icon="trash" variant="danger" blocked={can("admin")} onClick={() => setDeleting(true)}>
              Delete
            </Button>
          </>
        }
      />
      <div className="stack stack--lg">
        <Card title="Teams">
          {personTeams.length ? (
            <span className="row">
              {personTeams.map((t) => (
                <Link key={t.id} to={`/people/teams/${t.id}`}>
                  <Badge tone="info" icon="group">
                    {t.name}
                  </Badge>
                </Link>
              ))}
            </span>
          ) : (
            <p className="muted">Not on any team. Edit the person to put them on one.</p>
          )}
          <p className="muted">Their devices are on the same teams, and join any group whose rule matches those teams.</p>
        </Card>

        <Card
          title={`Devices (${person.device_count})`}
          flush
          actions={
            <Button size="sm" icon="plus" variant="primary" blocked={can("operator")} onClick={() => setAssigning(true)}>
              Assign devices
            </Button>
          }
        >
          {devices.isPending ? <Loading label="Loading devices" /> : null}
          {devices.isError ? <ErrorNote error={devices.error} retry={() => void devices.refetch()} /> : null}
          {devices.data && items.length === 0 ? <p className="card__empty muted">No devices assigned to {person.name} yet.</p> : null}
          {items.length > 0 ? <DeviceTable
              caption={`Devices assigned to ${person.name}`}
              items={items}
              column={{ header: "Own team", cell: (d) => (d.team ? <Link to={`/people/teams/${d.team.id}`}>{d.team.name}</Link> : <span className="muted">None</span>) }}
              action={(d) => (
                <Button size="sm" blocked={can("operator")} onClick={() => void unassign(d)}>
                  Unassign
                </Button>
              )}
            /> : null}
          {devices.data ? <Pagination total={devices.data.total} limit={LIMIT} offset={offset} onChange={setOffset} noun="device" /> : null}
        </Card>
      </div>

      <PersonDialog open={editing} onClose={() => setEditing(false)} person={person} />
      <DevicePicker
        open={assigning}
        onClose={() => setAssigning(false)}
        title={`Assign devices to ${person.name}`}
        confirmLabel="Assign"
        exclude={new Set(items.map((d) => d.id))}
        onConfirm={async (ids) => {
          // One request per device; a device that belonged to someone else moves to this person.
          for (const deviceId of ids) await api.updateDevice(deviceId, { person_id: person.id });
          toast.ok(`Assigned ${plural(ids.length, "device")} to ${person.name}`);
          await reload();
        }}
      />
      <ConfirmDialog
        open={deleting}
        onClose={() => setDeleting(false)}
        title={`Delete ${person.name}?`}
        confirmLabel="Delete person"
        danger
        onConfirm={async () => {
          await api.deletePerson(person.id);
          toast.ok(`Deleted ${person.name}`);
          await reload();
          void navigate("/people");
        }}
      >
        <p>
          {person.device_count > 0
            ? `Their ${plural(person.device_count, "device")} stay in Forest, assigned to nobody, and leave groups that matched them through ${person.name} or their teams.`
            : `${person.name} has no devices assigned.`}
        </p>
      </ConfirmDialog>
    </>
  );
}

// ---- teams ----

export function TeamsPage() {
  useTitle("Teams");
  const can = useCan();
  const navigate = useNavigate();
  const teams = useTeams();
  const [creating, setCreating] = useState(false);
  const items = teams.data?.items ?? [];

  return (
    <>
      <PageHeader
        title="People"
        lead="A team is a set of people. A device belongs to the teams of its person, and a shared device nobody owns can be put on a team directly."
        actions={
          <Button variant="primary" icon="plus" blocked={can("admin")} onClick={() => setCreating(true)}>
            New team
          </Button>
        }
      />
      <SectionTabs value="teams" />
      {teams.isPending ? <Loading label="Loading teams" /> : null}
      {teams.isError ? <ErrorNote error={teams.error} retry={() => void teams.refetch()} /> : null}
      {teams.data && items.length === 0 ? (
        <EmptyState icon="group" title="No teams yet">
          <p>Make a team such as “Design” and put people on it. To give the team's devices a policy, create a group whose rule is “owner is on team Design” and assign the policy to that group.</p>
        </EmptyState>
      ) : null}
      {items.length > 0 ? (
        <Card flush>
          <div className="tablewrap">
            <table className="table">
              <caption className="sr-only">Teams</caption>
              <thead>
                <tr>
                  <th scope="col">Name</th>
                  <th scope="col">People</th>
                  <th scope="col">Devices</th>
                </tr>
              </thead>
              <tbody>
                {items.map((t) => (
                  <tr key={t.id}>
                    <td>
                      <Link className="table__main" to={`/people/teams/${t.id}`}>
                        {t.name}
                      </Link>
                      {t.description ? <div className="table__sub">{t.description}</div> : null}
                    </td>
                    <td>{plural(t.person_count, "person", "people")}</td>
                    <td>{plural(t.device_count, "device")}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </Card>
      ) : null}
      <TeamDialog
        open={creating}
        onClose={(t) => {
          setCreating(false);
          if (t) void navigate(`/people/teams/${t.id}`);
        }}
      />
    </>
  );
}

export function TeamPage() {
  const { id = "" } = useParams();
  const can = useCan();
  const toast = useToast();
  const reload = useReload();
  const navigate = useNavigate();
  const groups = useGroups();
  const [peopleOffset, setPeopleOffset] = useState(0);
  const [deviceOffset, setDeviceOffset] = useState(0);
  const [editing, setEditing] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [assigning, setAssigning] = useState(false);
  const [adding, setAdding] = useState(false);
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [busy, setBusy] = useState(false);

  const q = useQuery({ queryKey: ["teams", "one", id], queryFn: () => api.team(id), retry: notFoundRetry });
  const people = useQuery({
    queryKey: ["people", "team", id, peopleOffset],
    queryFn: () => api.people({ team_id: id, limit: LIMIT, offset: peopleOffset }),
    placeholderData: keepPreviousData,
    enabled: q.isSuccess,
  });
  const devices = useQuery({
    queryKey: ["devices", "team", id, deviceOffset],
    queryFn: () => api.devices({ team_id: id, limit: LIMIT, offset: deviceOffset, sort: "name" }),
    placeholderData: keepPreviousData,
    enabled: q.isSuccess,
  });
  const team = q.data;
  useTitle(team?.name ?? "Team");

  if (q.isPending) return <Loading label="Loading team" />;
  if (q.isError) {
    if (q.error instanceof ApiError && q.error.status === 404) return <NotFound what="team" />;
    return <ErrorNote error={q.error} retry={() => void q.refetch()} />;
  }
  if (!team) return null;

  const members = people.data?.items ?? [];
  const deviceItems = devices.data?.items ?? [];
  const usedBy = (groups.data?.items ?? []).filter((g) => arr(g.rule?.team_ids).includes(team.id));

  const takeOff = async (d: Device) => {
    try {
      await api.updateDevice(d.id, { team_id: "" });
      toast.ok(`${d.name} is off ${team.name}`);
      await reload();
    } catch (e) {
      toast.error(e);
    }
  };

  const remove = async () => {
    setBusy(true);
    try {
      await api.removeTeamPeople(team.id, [...picked]);
      toast.ok(`Took ${plural(picked.size, "person", "people")} off ${team.name}`);
      setPicked(new Set());
      await reload();
    } catch (e) {
      toast.error(e);
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <PageHeader
        back={{ to: "/people/teams", label: "Teams" }}
        title={team.name}
        lead={team.description || undefined}
        actions={
          <>
            <Button icon="edit" blocked={can("admin")} onClick={() => setEditing(true)}>
              Edit
            </Button>
            <Button icon="trash" variant="danger" blocked={can("admin") ?? (usedBy.length ? `A group rule uses this team: change ${usedBy.map((g) => g.name).join(", ")} first` : null)} onClick={() => setDeleting(true)}>
              Delete
            </Button>
          </>
        }
      />
      <div className="stack stack--lg">
        <Card title="Groups that follow this team">
          {usedBy.length ? (
            <ul className="bullets">
              {usedBy.map((g) => (
                <li key={g.id}>
                  <Link to={`/groups/${g.id}`}>{g.name}</Link> ({plural(g.device_count, "device")})
                </li>
              ))}
            </ul>
          ) : (
            <p className="muted">
              None yet. To give this team's devices a policy, create a group under <Link to="/groups">Groups</Link> with a rule that ticks {team.name} under “On any of these teams”, then assign the policy to that group.
            </p>
          )}
        </Card>

        <Card
          title={`People (${team.person_count})`}
          flush
          actions={
            <span className="row">
              {picked.size > 0 ? (
                <Button size="sm" busy={busy} blocked={can("operator")} onClick={() => void remove()}>
                  Take {picked.size} off team
                </Button>
              ) : null}
              <Button size="sm" icon="plus" variant="primary" blocked={can("operator")} onClick={() => setAdding(true)}>
                Add people
              </Button>
            </span>
          }
        >
          {people.isPending ? <Loading label="Loading people" /> : null}
          {people.isError ? <ErrorNote error={people.error} retry={() => void people.refetch()} /> : null}
          {people.data && members.length === 0 ? <p className="card__empty muted">Nobody on this team yet.</p> : null}
          {members.length > 0 ? (
            <div className="tablewrap">
              <table className="table">
                <caption className="sr-only">People on {team.name}</caption>
                <thead>
                  <tr>
                    <th scope="col" className="table__check">
                      <span className="sr-only">Select</span>
                    </th>
                    <th scope="col">Name</th>
                    <th scope="col">Devices</th>
                  </tr>
                </thead>
                <tbody>
                  {members.map((p) => (
                    <tr key={p.id}>
                      <td className="table__check">
                        <input
                          type="checkbox"
                          className="check"
                          aria-label={`Select ${p.name}`}
                          checked={picked.has(p.id)}
                          onChange={() =>
                            setPicked((cur) => {
                              const next = new Set(cur);
                              if (next.has(p.id)) next.delete(p.id);
                              else next.add(p.id);
                              return next;
                            })
                          }
                        />
                      </td>
                      <td>
                        <Link className="table__main" to={`/people/${p.id}`}>
                          {p.name}
                        </Link>
                        {p.email ? <div className="table__sub">{p.email}</div> : null}
                      </td>
                      <td>{plural(p.device_count, "device")}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ) : null}
          {people.data ? <Pagination total={people.data.total} limit={LIMIT} offset={peopleOffset} onChange={setPeopleOffset} noun="person" /> : null}
        </Card>

        <Card
          title={`Devices (${team.device_count})`}
          flush
          actions={
            <Button size="sm" icon="plus" variant="primary" blocked={can("operator")} onClick={() => setAssigning(true)}>
              Assign shared devices
            </Button>
          }
        >
          {devices.isPending ? <Loading label="Loading devices" /> : null}
          {devices.isError ? <ErrorNote error={devices.error} retry={() => void devices.refetch()} /> : null}
          {devices.data && deviceItems.length === 0 ? <p className="card__empty muted">No devices yet. Assign a shared device to the team here, or put people on the team and their devices follow.</p> : null}
          {deviceItems.length > 0 ? (
            <DeviceTable
              caption={`Devices of ${team.name}`}
              items={deviceItems}
              column={{
                header: "On the team",
                cell: (d) =>
                  d.team_id === team.id ? (
                    d.person ? (
                      <>
                        Directly, and assigned to <Link to={`/people/${d.person.id}`}>{d.person.name}</Link>
                      </>
                    ) : (
                      "Directly, shared"
                    )
                  ) : d.person ? (
                    <>
                      Through <Link to={`/people/${d.person.id}`}>{d.person.name}</Link>
                    </>
                  ) : null,
              }}
              action={(d) =>
                d.team_id === team.id ? (
                  <Button size="sm" blocked={can("operator")} onClick={() => void takeOff(d)}>
                    Take off team
                  </Button>
                ) : null
              }
            />
          ) : null}
          {devices.data ? <Pagination total={devices.data.total} limit={LIMIT} offset={deviceOffset} onChange={setDeviceOffset} noun="device" /> : null}
        </Card>
      </div>

      <TeamDialog open={editing} onClose={() => setEditing(false)} team={team} />
      <DevicePicker
        open={assigning}
        onClose={() => setAssigning(false)}
        title={`Assign shared devices to ${team.name}`}
        confirmLabel="Assign to team"
        exclude={new Set(deviceItems.filter((d) => d.team_id === team.id).map((d) => d.id))}
        onConfirm={async (ids) => {
          // A device has one team of its own; one that was on another team moves here.
          for (const deviceId of ids) await api.updateDevice(deviceId, { team_id: team.id });
          toast.ok(`Assigned ${plural(ids.length, "device")} to ${team.name}`);
          await reload();
        }}
      />
      <PersonPicker
        open={adding}
        onClose={() => setAdding(false)}
        title={`Add people to ${team.name}`}
        confirmLabel="Add to team"
        exclude={new Set(members.map((p) => p.id))}
        onConfirm={async (ids) => {
          await api.addTeamPeople(team.id, ids);
          toast.ok(`Added ${plural(ids.length, "person", "people")} to ${team.name}`);
          await reload();
        }}
      />
      <ConfirmDialog
        open={deleting}
        onClose={() => setDeleting(false)}
        title={`Delete the team ${team.name}?`}
        confirmLabel="Delete team"
        danger
        onConfirm={async () => {
          await api.deleteTeam(team.id);
          toast.ok(`Deleted ${team.name}`);
          await reload();
          void navigate("/people/teams");
        }}
      >
        <p>Its {plural(team.person_count, "person", "people")} and all devices stay in Forest. Devices that were on the team directly are on no team afterwards.</p>
      </ConfirmDialog>
    </>
  );
}
