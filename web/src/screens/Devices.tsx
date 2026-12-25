// The device list: search, filters, sorting and paging all live in the URL so
// a view can be bookmarked or sent to a colleague.
import { useEffect, useMemo, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { keepPreviousData, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../api/endpoints";
import type { Device } from "../api/types";
import { arr } from "../api/types";
import { COMMANDS, channelLabel, commandLabel } from "../lib/labels";
import { plural } from "../lib/format";
import { PLATFORMS, platformLabel } from "../lib/platform";
import { roleAllows, useCan, useDebounced, useRole, useTitle } from "../session";
import { Dialog } from "../ui/Dialog";
import { Icon } from "../ui/Icon";
import { Menu } from "../ui/Menu";
import type { MenuItem } from "../ui/Menu";
import { useToast } from "../ui/Toast";
import { Button, Card, EmptyState, ErrorNote, LinkButton, Loading, PageHeader, Pagination, cx } from "../ui/core";
import { SelectField } from "../ui/form";
import { ADMIN_COMMANDS, CommandDialog, SINGLE_ONLY } from "./commands";
import { ComplianceBadge, DeviceName, Presence, ownerOf, useGroups } from "./shared";

const LIMIT = 25;

const COLUMNS: { key: string; label: string; sort?: string; hide?: "sm" | "md" | "lg" }[] = [
  { key: "name", label: "Name", sort: "name" },
  // On a phone the icon next to the name already says the platform.
  { key: "platform", label: "Platform", sort: "platform", hide: "sm" },
  { key: "os", label: "OS version", sort: "os_version", hide: "lg" },
  { key: "user", label: "Owner", sort: "user", hide: "md" },
  { key: "compliance", label: "Compliance", hide: "md" },
  { key: "seen", label: "Last seen", sort: "last_seen" },
];

function SortHeader({ label, sortKey, current, onSort }: { label: string; sortKey: string; current: string; onSort: (s: string) => void }) {
  const asc = current === sortKey;
  const desc = current === "-" + sortKey;
  return (
    <button type="button" className={cx("sortbtn", (asc || desc) && "sortbtn--on")} onClick={() => onSort(asc ? "-" + sortKey : sortKey)}>
      {label}
      {asc ? <Icon name="arrowUp" size={13} /> : desc ? <Icon name="arrowDown" size={13} /> : null}
      <span className="sr-only">{asc ? ", sorted ascending. Sort descending" : desc ? ", sorted descending. Sort ascending" : ". Sort ascending"}</span>
    </button>
  );
}

function AddToGroupDialog({ open, onClose, devices }: { open: boolean; onClose: () => void; devices: Device[] }) {
  const groups = useGroups();
  const toast = useToast();
  const qc = useQueryClient();
  const [groupId, setGroupId] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const choices = (groups.data?.items ?? []).filter((g) => !g.dynamic && !g.builtin);

  const submit = async () => {
    const g = choices.find((c) => c.id === groupId);
    if (!g) {
      setError(new Error("Choose a group."));
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await api.addGroupDevices(g.id, devices.map((d) => d.id));
      await Promise.all([qc.invalidateQueries({ queryKey: ["groups"] }), qc.invalidateQueries({ queryKey: ["devices"] })]);
      toast.ok(`Added ${plural(devices.length, "device")} to ${g.name}`);
      onClose();
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog
      open={open}
      onClose={onClose}
      title={`Add ${plural(devices.length, "device")} to a group`}
      size="sm"
      onSubmit={(e) => {
        e.preventDefault();
        void submit();
      }}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy} blocked={choices.length === 0 ? "Create a group first" : null}>
            Add to group
          </Button>
        </>
      }
    >
      {choices.length === 0 ? (
        <p>
          There are no groups you can add devices to by hand yet. Create one under Groups; groups with rules fill themselves.
        </p>
      ) : (
        <SelectField label="Group" value={groupId} onChange={(e) => setGroupId(e.target.value)} options={[{ value: "", label: "Choose a group" }, ...choices.map((g) => ({ value: g.id, label: g.name }))]} help="Groups with rules are not listed: their members are chosen by the rule." />
      )}
      {error ? <ErrorNote error={error} /> : null}
    </Dialog>
  );
}

export function DevicesPage() {
  useTitle("Devices");
  const [params, setParams] = useSearchParams();
  const can = useCan();
  const role = useRole();
  const groups = useGroups();
  const caps = useQuery({ queryKey: ["capabilities"], queryFn: api.capabilities, staleTime: 60_000 });
  const channels = useQuery({ queryKey: ["channels"], queryFn: api.channels, staleTime: 60_000 });

  const p = (k: string) => params.get(k) ?? "";
  const [search, setSearch] = useState(p("q"));
  const term = useDebounced(search.trim(), 250);
  const offset = Math.max(0, (Number.parseInt(p("page"), 10) || 1) - 1) * LIMIT;
  const sort = p("sort");

  const set = (changes: Record<string, string>, keepPage = false) =>
    setParams(
      (cur) => {
        const next = new URLSearchParams(cur);
        for (const [k, v] of Object.entries(changes)) {
          if (v) next.set(k, v);
          else next.delete(k);
        }
        if (!keepPage) next.delete("page");
        return next;
      },
      { replace: true },
    );

  useEffect(() => {
    if (term !== p("q")) set({ q: term });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [term]);

  const filters = { platform: p("platform"), status: p("status"), group: p("group"), compliant: p("compliant"), channel: p("channel") };
  const filtered = Boolean(term || Object.values(filters).some(Boolean));

  const list = useQuery({
    queryKey: ["devices", "list", term, filters, sort, offset],
    queryFn: () =>
      api.devices({
        search: term || undefined,
        platform: filters.platform || undefined,
        status: filters.status || undefined,
        group_id: filters.group || undefined,
        channel: filters.channel || undefined,
        compliant: filters.compliant === "yes" ? true : filters.compliant === "no" ? false : undefined,
        sort: sort || undefined,
        limit: LIMIT,
        offset,
      }),
    placeholderData: keepPreviousData,
    refetchInterval: 15_000,
  });

  const items = useMemo(() => list.data?.items ?? [], [list.data]);
  const [picked, setPicked] = useState<Map<string, Device>>(new Map());
  const [command, setCommand] = useState<string | null>(null);
  const [grouping, setGrouping] = useState(false);
  const selected = [...picked.values()];
  const allOnPage = items.length > 0 && items.every((d) => picked.has(d.id));

  const toggle = (d: Device) =>
    setPicked((cur) => {
      const next = new Map(cur);
      if (next.has(d.id)) next.delete(d.id);
      else next.set(d.id, d);
      return next;
    });
  const togglePage = () =>
    setPicked((cur) => {
      const next = new Map(cur);
      if (allOnPage) items.forEach((d) => next.delete(d.id));
      else items.forEach((d) => next.set(d.id, d));
      return next;
    });

  const isAdmin = roleAllows(role, "admin");
  const bulkCommands: MenuItem[] = arr(caps.data?.commands)
    .filter((c) => !SINGLE_ONLY.has(c) && (isAdmin || !ADMIN_COMMANDS.has(c) || c === "run_script"))
    .map((c) => ({ id: c, label: commandLabel(c), icon: COMMANDS[c]?.icon, blocked: can("operator"), onSelect: () => setCommand(c) }));

  const selectClass = "input input--select";

  return (
    <>
      <PageHeader
        title="Devices"
        lead="Every device Forest knows about, across all platforms."
        actions={
          <LinkButton to="/enrollment" variant="primary" icon="plus">
            Enroll a device
          </LinkButton>
        }
      />

      <div className="toolbar" role="search">
        <div className="toolbar__search">
          <Icon name="search" size={16} />
          <input className="input" type="search" placeholder="Search by name, serial, model or owner" aria-label="Search devices" value={search} onChange={(e) => setSearch(e.target.value)} />
        </div>
        <select className={selectClass} aria-label="Platform" value={filters.platform} onChange={(e) => set({ platform: e.target.value })}>
          <option value="">All platforms</option>
          {PLATFORMS.map((pl) => (
            <option key={pl} value={pl}>
              {platformLabel(pl)}
            </option>
          ))}
        </select>
        <select className={selectClass} aria-label="Status" value={filters.status} onChange={(e) => set({ status: e.target.value })}>
          <option value="">Any status</option>
          <option value="enrolled">Enrolled</option>
          <option value="pending">Waiting for approval</option>
          <option value="unenrolled">Unenrolled</option>
        </select>
        <select className={selectClass} aria-label="Compliance" value={filters.compliant} onChange={(e) => set({ compliant: e.target.value })}>
          <option value="">Any compliance</option>
          <option value="yes">Compliant</option>
          <option value="no">Not compliant</option>
        </select>
        <select className={selectClass} aria-label="Group" value={filters.group} onChange={(e) => set({ group: e.target.value })}>
          <option value="">All groups</option>
          {(groups.data?.items ?? [])
            .filter((g) => !g.builtin)
            .map((g) => (
              <option key={g.id} value={g.id}>
                {g.name}
              </option>
            ))}
        </select>
        <select className={selectClass} aria-label="Managed through" value={filters.channel} onChange={(e) => set({ channel: e.target.value })}>
          <option value="">Any connection</option>
          {(channels.data?.items ?? []).map((c) => (
            <option key={c.id} value={c.id}>
              {c.name || channelLabel(c.id)}
            </option>
          ))}
        </select>
        {filtered ? (
          <Button
            variant="ghost"
            icon="x"
            onClick={() => {
              setSearch("");
              setParams(sort ? { sort } : {}, { replace: true });
            }}
          >
            Clear filters
          </Button>
        ) : null}
      </div>

      {selected.length > 0 ? (
        <div className="bulkbar" role="region" aria-label="Actions for selected devices">
          <strong>{plural(selected.length, "device")} selected</strong>
          <Menu label="Send a command" icon="terminal" items={bulkCommands} align="start" />
          <Button icon="group" blocked={can("operator")} onClick={() => setGrouping(true)}>
            Add to group
          </Button>
          <span className="toolbar__spacer" />
          <Button variant="ghost" onClick={() => setPicked(new Map())}>
            Clear selection
          </Button>
        </div>
      ) : null}

      {list.isPending ? (
        <Loading label="Loading devices" />
      ) : list.isError ? (
        <ErrorNote error={list.error} retry={() => void list.refetch()} />
      ) : items.length === 0 ? (
        filtered ? (
          <EmptyState icon="search" title="No device matches these filters">
            <p>Try a different search, or clear the filters to see every device.</p>
          </EmptyState>
        ) : (
          <EmptyState
            icon="device"
            title="No devices yet"
            actions={
              <>
                <LinkButton to="/enrollment" variant="primary">
                  Create an enrollment link
                </LinkButton>
                <LinkButton to="/setup">Open the setup guide</LinkButton>
              </>
            }
          >
            <p>Devices show up here as soon as they enroll. Make an enrollment link, open it on the device, and follow the steps it shows.</p>
          </EmptyState>
        )
      ) : (
        <Card flush>
          <div className="tablewrap">
            <table className="table">
              <caption className="sr-only">Devices</caption>
              <thead>
                <tr>
                  <th scope="col" className="table__check">
                    <input type="checkbox" className="check" aria-label="Select every device on this page" checked={allOnPage} onChange={togglePage} />
                  </th>
                  {COLUMNS.map((c) => (
                    <th
                      key={c.key}
                      scope="col"
                      className={c.hide ? `col-${c.hide}` : undefined}
                      aria-sort={c.sort ? (sort === c.sort ? "ascending" : sort === "-" + c.sort ? "descending" : "none") : undefined}
                    >
                      {c.sort ? <SortHeader label={c.label} sortKey={c.sort} current={sort} onSort={(s) => set({ sort: s })} /> : c.label}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {items.map((d) => (
                  <tr key={d.id} className={picked.has(d.id) ? "is-picked" : undefined}>
                    <td className="table__check">
                      <input type="checkbox" className="check" aria-label={`Select ${d.name}`} checked={picked.has(d.id)} onChange={() => toggle(d)} />
                    </td>
                    <td>
                      <DeviceName device={d} />
                      <div className="table__sub">{[d.model, d.serial].filter(Boolean).join(", ")}</div>
                    </td>
                    <td className="col-sm">{platformLabel(d.platform)}</td>
                    <td className="col-lg">{d.os_version || <span className="muted">Unknown</span>}</td>
                    <td className="col-md">{ownerOf(d) || <span className="muted">Nobody</span>}</td>
                    <td className="col-md">{d.status === "enrolled" ? <ComplianceBadge compliant={d.compliant} /> : null}</td>
                    <td>
                      <Presence device={d} />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <Pagination total={list.data.total} limit={LIMIT} offset={offset} noun="device" onChange={(o) => set({ page: o > 0 ? String(o / LIMIT + 1) : "" }, true)} />
        </Card>
      )}

      <CommandDialog
        type={command}
        devices={selected}
        onClose={() => {
          setCommand(null);
        }}
      />
      <AddToGroupDialog open={grouping} onClose={() => setGrouping(false)} devices={selected} />
    </>
  );
}
