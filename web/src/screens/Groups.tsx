// Groups: hand-picked sets of devices, or sets that fill themselves from a rule.
import { useEffect, useState } from "react";
import type { FormEvent } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { keepPreviousData, useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError, fieldsOf } from "../api/client";
import { api } from "../api/endpoints";
import type { Group, GroupRule, Platform } from "../api/types";
import { arr } from "../api/types";
import { plural } from "../lib/format";
import { PLATFORMS, platformLabel, platformList } from "../lib/platform";
import { useCan, useTitle } from "../session";
import { ConfirmDialog, Dialog } from "../ui/Dialog";
import { useToast } from "../ui/Toast";
import { Badge, Button, Card, EmptyState, ErrorNote, Loading, PageHeader, Pagination } from "../ui/core";
import { CheckGroup, Segmented, TextField } from "../ui/form";
import { NotFound } from "./NotFound";
import { ComplianceBadge, DeviceName, DevicePicker, Presence, ownerOf, useGroups, useTeams } from "./shared";

interface RuleForm {
  platforms: Platform[];
  name_contains: string;
  model_contains: string;
  os_version_min: string;
  os_version_max: string;
  supervised: "any" | "yes" | "no";
  assigned_user_contains: string;
  team_ids: string[];
  /** Kept as is: the console has no person picker yet, and dropping them would change the group. */
  person_ids: string[];
}

export function ruleToForm(rule: GroupRule | null | undefined): RuleForm {
  return {
    platforms: arr(rule?.platforms) as Platform[],
    name_contains: rule?.name_contains ?? "",
    model_contains: rule?.model_contains ?? "",
    os_version_min: rule?.os_version_min ?? "",
    os_version_max: rule?.os_version_max ?? "",
    supervised: rule?.supervised === true ? "yes" : rule?.supervised === false ? "no" : "any",
    assigned_user_contains: rule?.assigned_user_contains ?? "",
    team_ids: arr(rule?.team_ids),
    person_ids: arr(rule?.person_ids),
  };
}

export function formToRule(f: RuleForm): GroupRule {
  const rule: Record<string, unknown> = {};
  if (f.platforms.length) rule.platforms = f.platforms;
  for (const k of ["name_contains", "model_contains", "os_version_min", "os_version_max", "assigned_user_contains"] as const) {
    if (f[k].trim()) rule[k] = f[k].trim();
  }
  if (f.supervised !== "any") rule.supervised = f.supervised === "yes";
  if (f.team_ids.length) rule.team_ids = f.team_ids;
  if (f.person_ids.length) rule.person_ids = f.person_ids;
  return rule as GroupRule;
}

/** A rule in a sentence, for lists and headers. */
export function describeRule(rule: GroupRule | null | undefined, teamNames: Map<string, string> = new Map()): string {
  if (!rule) return "";
  const parts: string[] = [];
  if (arr(rule.platforms).length) parts.push(`runs ${platformList(arr(rule.platforms)).replace(/ and /, " or ")}`);
  if (rule.name_contains) parts.push(`name contains “${rule.name_contains}”`);
  if (rule.model_contains) parts.push(`model contains “${rule.model_contains}”`);
  if (rule.os_version_min && rule.os_version_max) parts.push(`OS version from ${rule.os_version_min} to ${rule.os_version_max}`);
  else if (rule.os_version_min) parts.push(`OS version ${rule.os_version_min} or newer`);
  else if (rule.os_version_max) parts.push(`OS version ${rule.os_version_max} or older`);
  if (rule.supervised === true) parts.push("is supervised");
  if (rule.supervised === false) parts.push("is not supervised");
  if (rule.assigned_user_contains) parts.push(`owner contains “${rule.assigned_user_contains}”`);
  const teams = arr(rule.team_ids).map((t) => teamNames.get(t) ?? "a deleted team");
  if (teams.length) parts.push(`belongs to someone on ${teams.length === 1 ? "the team" : "any of the teams"} ${teams.join(", ")}`);
  const people = arr(rule.person_ids).length;
  if (people) parts.push(`is assigned to ${people === 1 ? "a chosen person" : `one of ${people} chosen people`}`);
  if (parts.length === 0) return "Every device";
  return "Every device that " + parts.join(", and ");
}

export function useTeamNames(): Map<string, string> {
  const teams = useTeams();
  return new Map((teams.data?.items ?? []).map((t) => [t.id, t.name]));
}

function RuleBuilder({ value, onChange }: { value: RuleForm; onChange: (f: RuleForm) => void }) {
  const set = <K extends keyof RuleForm>(k: K, v: RuleForm[K]) => onChange({ ...value, [k]: v });
  const teams = useTeams();
  const teamNames = useTeamNames();
  const teamOptions = (teams.data?.items ?? []).map((t) => ({ value: t.id, label: t.name }));
  return (
    <fieldset className="rulebox">
      <legend>A device joins when all of these are true</legend>
      <CheckGroup legend="Platform is any of" help="Leave all unticked to match every platform." values={value.platforms} onChange={(v) => set("platforms", v)} options={PLATFORMS.map((p) => ({ value: p, label: platformLabel(p) }))} />
      <div className="formgrid formgrid--2">
        <TextField label="Name contains" optional value={value.name_contains} onChange={(e) => set("name_contains", e.target.value)} />
        <TextField label="Model contains" optional value={value.model_contains} onChange={(e) => set("model_contains", e.target.value)} />
        <TextField label="OS version at least" optional value={value.os_version_min} onChange={(e) => set("os_version_min", e.target.value)} placeholder="14.0" />
        <TextField label="OS version at most" optional value={value.os_version_max} onChange={(e) => set("os_version_max", e.target.value)} placeholder="15.9" />
        <TextField label="Owner contains" optional help="Matches the assigned person's name or email, or an older owner label." value={value.assigned_user_contains} onChange={(e) => set("assigned_user_contains", e.target.value)} placeholder="@example.test" />
      </div>
      {teamOptions.length ? (
        <CheckGroup legend="Owner is on any of these teams" help="Leave all unticked to ignore teams. A device follows its person: when they join or leave a team, the device joins or leaves this group." values={value.team_ids} onChange={(v) => set("team_ids", v)} options={teamOptions} />
      ) : (
        <p className="field__help">
          To match devices by team, first create teams under <Link to="/people/teams">People, Teams</Link> and put people on them.
        </p>
      )}
      <Segmented
        legend="Supervised"
        value={value.supervised}
        onChange={(v) => set("supervised", v)}
        options={[
          { value: "any", label: "Either" },
          { value: "yes", label: "Supervised only" },
          { value: "no", label: "Not supervised" },
        ]}
      />
      <p className="rulebox__summary" aria-live="polite">
        {describeRule(formToRule(value), teamNames)}
      </p>
    </fieldset>
  );
}

function GroupDialog({ open, onClose, group }: { open: boolean; onClose: (created?: Group) => void; group?: Group }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [kind, setKind] = useState<"static" | "dynamic">("static");
  const [rule, setRule] = useState<RuleForm>(ruleToForm(null));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);

  useEffect(() => {
    if (open) {
      setName(group?.name ?? "");
      setDescription(group?.description ?? "");
      setKind(group?.dynamic ? "dynamic" : "static");
      setRule(ruleToForm(group?.rule));
      setError(null);
    }
  }, [open, group]);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      const body = { name: name.trim(), description: description.trim(), ...(kind === "dynamic" ? { rule: formToRule(rule) } : {}) };
      const saved = group ? await api.updateGroup(group.id, body) : await api.createGroup(body);
      await qc.invalidateQueries({ queryKey: ["groups"] });
      await qc.invalidateQueries({ queryKey: ["devices"] });
      toast.ok(group ? "Saved" : `Created ${saved.name}`);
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
      title={group ? `Edit ${group.name}` : "New group"}
      size={kind === "dynamic" ? "lg" : "md"}
      onSubmit={(e) => void submit(e)}
      footer={
        <>
          <Button onClick={() => onClose()}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            {group ? "Save" : "Create group"}
          </Button>
        </>
      }
    >
      <TextField label="Name" value={name} onChange={(e) => setName(e.target.value)} error={fe.name} required autoFocus />
      <TextField label="Description" optional value={description} onChange={(e) => setDescription(e.target.value)} error={fe.description} />
      {group ? null : (
        <Segmented
          legend="Members"
          value={kind}
          onChange={setKind}
          options={[
            { value: "static", label: "I choose them" },
            { value: "dynamic", label: "A rule chooses them" },
          ]}
        />
      )}
      {kind === "dynamic" ? <RuleBuilder value={rule} onChange={setRule} /> : group ? null : <p className="muted">You add and remove devices yourself. This cannot be changed to a rule later.</p>}
      {error && Object.keys(fe).length === 0 ? <ErrorNote error={error} /> : null}
    </Dialog>
  );
}

export function GroupsPage() {
  useTitle("Groups");
  const can = useCan();
  const groups = useGroups();
  const teamNames = useTeamNames();
  const navigate = useNavigate();
  const [creating, setCreating] = useState(false);
  const items = groups.data?.items ?? [];
  const own = items.filter((g) => !g.builtin);

  return (
    <>
      <PageHeader
        title="Groups"
        lead="Groups decide which devices a policy applies to and make bulk actions quicker."
        actions={
          <Button variant="primary" icon="plus" blocked={can("admin")} onClick={() => setCreating(true)}>
            New group
          </Button>
        }
      />
      {groups.isPending ? <Loading label="Loading groups" /> : null}
      {groups.isError ? <ErrorNote error={groups.error} retry={() => void groups.refetch()} /> : null}
      {groups.data ? (
        <>
          <Card flush>
            <div className="tablewrap">
              <table className="table">
                <caption className="sr-only">Groups</caption>
                <thead>
                  <tr>
                    <th scope="col">Name</th>
                    <th scope="col">Members</th>
                    <th scope="col" className="col-md">
                      Chosen by
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {items.map((g) => (
                    <tr key={g.id}>
                      <td>
                        <Link className="table__main" to={`/groups/${g.id}`}>
                          {g.name}
                        </Link>
                        <div className="table__sub">{g.description || (g.builtin ? "Every device in Forest, always." : g.dynamic ? describeRule(g.rule, teamNames) : "")}</div>
                      </td>
                      <td>{plural(g.device_count, "device")}</td>
                      <td className="col-md">{g.builtin ? <Badge tone="muted">Built in</Badge> : g.dynamic ? <Badge tone="info">A rule</Badge> : <Badge tone="muted">By hand</Badge>}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </Card>
          {own.length === 0 ? (
            <EmptyState icon="group" title="No groups of your own yet">
              <p>Make a group for a team, a room or a kind of device, for example “Laptops” with a rule that matches macOS and Windows. Then assign policies to it.</p>
            </EmptyState>
          ) : null}
        </>
      ) : null}
      <GroupDialog
        open={creating}
        onClose={(g) => {
          setCreating(false);
          if (g) void navigate(`/groups/${g.id}`);
        }}
      />
    </>
  );
}

const LIMIT = 25;

export function GroupPage() {
  const { id = "" } = useParams();
  const can = useCan();
  const teamNames = useTeamNames();
  const qc = useQueryClient();
  const toast = useToast();
  const navigate = useNavigate();
  const [offset, setOffset] = useState(0);
  const [editing, setEditing] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [adding, setAdding] = useState(false);
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [busy, setBusy] = useState(false);

  const q = useQuery({ queryKey: ["groups", "one", id], queryFn: () => api.group(id), retry: (n, e) => !(e instanceof ApiError && e.status === 404) && n < 2 });
  const members = useQuery({
    queryKey: ["devices", "group", id, offset],
    queryFn: () => api.devices({ group_id: id, limit: LIMIT, offset, sort: "name" }),
    placeholderData: keepPreviousData,
    enabled: q.isSuccess,
  });
  const policies = useQuery({ queryKey: ["policies"], queryFn: api.policies });
  const group = q.data;
  useTitle(group?.name ?? "Group");

  if (q.isPending) return <Loading label="Loading group" />;
  if (q.isError) {
    if (q.error instanceof ApiError && q.error.status === 404) return <NotFound what="group" />;
    return <ErrorNote error={q.error} retry={() => void q.refetch()} />;
  }
  if (!group) return null;

  const manual = !group.dynamic && !group.builtin;
  const items = members.data?.items ?? [];
  const assigned = (policies.data?.items ?? []).filter((p) => arr(p.group_ids).includes(group.id));
  const reload = () => Promise.all([qc.invalidateQueries({ queryKey: ["groups"] }), qc.invalidateQueries({ queryKey: ["devices"] })]);

  const remove = async () => {
    setBusy(true);
    try {
      await api.removeGroupDevices(group.id, [...picked]);
      toast.ok(`Removed ${plural(picked.size, "device")} from ${group.name}`);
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
        back={{ to: "/groups", label: "Groups" }}
        title={group.name}
        lead={group.description || (group.builtin ? "Every device in Forest, always. Assign a policy here to apply it to everything." : undefined)}
        actions={
          group.builtin ? null : (
            <>
              <Button icon="edit" blocked={can("admin")} onClick={() => setEditing(true)}>
                Edit
              </Button>
              <Button icon="trash" variant="danger" blocked={can("admin")} onClick={() => setDeleting(true)}>
                Delete
              </Button>
            </>
          )
        }
      />
      <div className="stack stack--lg">
        {group.dynamic ? (
          <Card title="Rule">
            <p>{describeRule(group.rule, teamNames)}.</p>
            <p className="muted">Devices join and leave on their own as their details change.</p>
          </Card>
        ) : null}

        <Card
          title={`Members (${group.device_count})`}
          flush
          actions={
            manual ? (
              <span className="row">
                {picked.size > 0 ? (
                  <Button size="sm" busy={busy} blocked={can("operator")} onClick={() => void remove()}>
                    Remove {picked.size} from group
                  </Button>
                ) : null}
                <Button size="sm" icon="plus" variant="primary" blocked={can("operator")} onClick={() => setAdding(true)}>
                  Add devices
                </Button>
              </span>
            ) : null
          }
        >
          {members.isPending ? <Loading label="Loading members" /> : null}
          {members.isError ? <ErrorNote error={members.error} retry={() => void members.refetch()} /> : null}
          {members.data && items.length === 0 ? (
            <p className="card__empty muted">{group.dynamic ? "No device matches the rule right now." : group.builtin ? "No devices have enrolled yet." : "Nobody here yet. Add devices to start using this group."}</p>
          ) : null}
          {items.length > 0 ? (
            <div className="tablewrap">
              <table className="table">
                <caption className="sr-only">Devices in {group.name}</caption>
                <thead>
                  <tr>
                    {manual ? (
                      <th scope="col" className="table__check">
                        <span className="sr-only">Select</span>
                      </th>
                    ) : null}
                    <th scope="col">Name</th>
                    <th scope="col" className="col-md">
                      Owner
                    </th>
                    <th scope="col" className="col-md">
                      Compliance
                    </th>
                    <th scope="col">Last seen</th>
                  </tr>
                </thead>
                <tbody>
                  {items.map((d) => (
                    <tr key={d.id}>
                      {manual ? (
                        <td className="table__check">
                          <input
                            type="checkbox"
                            className="check"
                            aria-label={`Select ${d.name}`}
                            checked={picked.has(d.id)}
                            onChange={() =>
                              setPicked((cur) => {
                                const next = new Set(cur);
                                if (next.has(d.id)) next.delete(d.id);
                                else next.add(d.id);
                                return next;
                              })
                            }
                          />
                        </td>
                      ) : null}
                      <td>
                        <DeviceName device={d} />
                        <div className="table__sub">{[platformLabel(d.platform), d.os_version].filter(Boolean).join(" ")}</div>
                      </td>
                      <td className="col-md">{ownerOf(d)}</td>
                      <td className="col-md">{d.status === "enrolled" ? <ComplianceBadge compliant={d.compliant} /> : null}</td>
                      <td>
                        <Presence device={d} />
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ) : null}
          {members.data ? <Pagination total={members.data.total} limit={LIMIT} offset={offset} onChange={setOffset} noun="device" /> : null}
        </Card>

        <Card title="Policies assigned to this group">
          {assigned.length === 0 ? (
            <p className="muted">
              None yet. Open a policy under <Link to="/policies">Policies</Link> and assign it to this group.
            </p>
          ) : (
            <ul className="bullets">
              {assigned.map((p) => (
                <li key={p.id}>
                  <Link to={`/policies/${p.id}`}>{p.name}</Link>
                  {p.enabled ? "" : " (turned off)"}
                </li>
              ))}
            </ul>
          )}
        </Card>
      </div>

      <GroupDialog open={editing} onClose={() => setEditing(false)} group={group} />
      <DevicePicker
        open={adding}
        onClose={() => setAdding(false)}
        title={`Add devices to ${group.name}`}
        confirmLabel="Add to group"
        exclude={new Set(items.map((d) => d.id))}
        onConfirm={async (ids) => {
          await api.addGroupDevices(group.id, ids);
          toast.ok(`Added ${plural(ids.length, "device")} to ${group.name}`);
          await reload();
        }}
      />
      <ConfirmDialog
        open={deleting}
        onClose={() => setDeleting(false)}
        title={`Delete the group ${group.name}?`}
        confirmLabel="Delete group"
        danger
        onConfirm={async () => {
          await api.deleteGroup(group.id);
          toast.ok(`Deleted ${group.name}`);
          await reload();
          void navigate("/groups");
        }}
      >
        <p>
          The {plural(group.device_count, "device")} in it stay in Forest. {assigned.length > 0 ? `${plural(assigned.length, "policy", "policies")} assigned only through this group will stop applying to them.` : "No policy is assigned to this group."}
        </p>
      </ConfirmDialog>
    </>
  );
}
