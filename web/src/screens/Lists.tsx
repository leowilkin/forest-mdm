// Three fleet-wide lists: software titles, the command history and the audit log.
import { useEffect, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { api } from "../api/endpoints";
import type { AuditEntry } from "../api/types";
import { COMMANDS, COMMAND_STATUS, actionLabel, commandLabel } from "../lib/labels";
import { formatDateTime, plural, relativeTime } from "../lib/format";
import { roleAllows, useDebounced, useRole, useTitle } from "../session";
import { Icon } from "../ui/Icon";
import { Button, Card, EmptyState, ErrorNote, Loading, Note, PageHeader, Pagination, RawDisclosure } from "../ui/core";
import { CommandList, anyActive } from "./commands";
import { asRecord, useDeviceIndex } from "./shared";

const LIMIT = 50;

function usePage(): [number, (offset: number) => void] {
  const [params, setParams] = useSearchParams();
  const page = Math.max(1, Number.parseInt(params.get("page") ?? "1", 10) || 1);
  return [
    (page - 1) * LIMIT,
    (offset) =>
      setParams(
        (cur) => {
          const next = new URLSearchParams(cur);
          if (offset > 0) next.set("page", String(offset / LIMIT + 1));
          else next.delete("page");
          return next;
        },
        { replace: true },
      ),
  ];
}

function useParam(key: string): [string, (v: string) => void] {
  const [params, setParams] = useSearchParams();
  return [
    params.get(key) ?? "",
    (v) =>
      setParams(
        (cur) => {
          const next = new URLSearchParams(cur);
          if (v) next.set(key, v);
          else next.delete(key);
          next.delete("page");
          return next;
        },
        { replace: true },
      ),
  ];
}

// ---- software ----

export function SoftwarePage() {
  useTitle("Software");
  const [q, setQ] = useParam("q");
  const [text, setText] = useState(q);
  const term = useDebounced(text.trim(), 250);
  const [offset, setOffset] = usePage();
  useEffect(() => {
    if (term !== q) setQ(term);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [term]);

  const list = useQuery({
    queryKey: ["software", term, offset],
    queryFn: () => api.software({ search: term || undefined, limit: LIMIT, offset }),
    placeholderData: keepPreviousData,
  });
  const items = list.data?.items ?? [];

  return (
    <>
      <PageHeader title="Software" lead="Every app and package your devices have reported, with how many devices have each version." />
      <div className="toolbar" role="search">
        <div className="toolbar__search">
          <Icon name="search" size={16} />
          <input className="input" type="search" placeholder="Search software by name" aria-label="Search software" value={text} onChange={(e) => setText(e.target.value)} />
        </div>
      </div>
      {list.isPending ? (
        <Loading label="Loading software" />
      ) : list.isError ? (
        <ErrorNote error={list.error} retry={() => void list.refetch()} />
      ) : items.length === 0 ? (
        term ? (
          <EmptyState icon="search" title={`Nothing called “${term}”`}>
            <p>No device has reported software with that name. Check the spelling or try part of the name.</p>
          </EmptyState>
        ) : (
          <EmptyState icon="box" title="No software reported yet">
            <p>Devices send their software list when they check in. It appears here after the first device enrolls and reports.</p>
          </EmptyState>
        )
      ) : (
        <Card flush>
          <div className="tablewrap">
            <table className="table">
              <caption className="sr-only">Software across all devices</caption>
              <thead>
                <tr>
                  <th scope="col">Name</th>
                  <th scope="col">Version</th>
                  <th scope="col" className="col-md">
                    Installed from
                  </th>
                  <th scope="col">Devices</th>
                </tr>
              </thead>
              <tbody>
                {items.map((s, i) => (
                  <tr key={`${s.name}|${s.version}|${s.source}|${i}`}>
                    <td className="table__main">{s.name}</td>
                    <td>{s.version || <span className="muted">Unknown</span>}</td>
                    <td className="col-md">{s.source}</td>
                    <td>{plural(s.device_count, "device")}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <Pagination total={list.data.total} limit={LIMIT} offset={offset} onChange={setOffset} noun="title" />
        </Card>
      )}
    </>
  );
}

// ---- commands ----

export function CommandsPage() {
  useTitle("Commands");
  const [status, setStatus] = useParam("status");
  const [type, setType] = useParam("type");
  const [device, setDevice] = useParam("device");
  const [offset, setOffset] = usePage();
  const index = useDeviceIndex();
  const list = useQuery({
    queryKey: ["commands", "all", status, type, device, offset],
    queryFn: () => api.commands({ status: status || undefined, type: type || undefined, device_id: device || undefined, limit: LIMIT, offset }),
    placeholderData: keepPreviousData,
    refetchInterval: (q) => (anyActive(q.state.data?.items) ? 3000 : 20_000),
  });
  const items = list.data?.items ?? [];
  const filtered = Boolean(status || type || device);
  const forDevice = device ? index.map.get(device) : undefined;

  return (
    <>
      <PageHeader title="Commands" lead="Everything that has been sent to devices, newest first. Open one to see what the device answered." />
      <div className="toolbar">
        <select className="input input--select" aria-label="Status" value={status} onChange={(e) => setStatus(e.target.value)}>
          <option value="">Any status</option>
          {Object.entries(COMMAND_STATUS).map(([k, v]) => (
            <option key={k} value={k}>
              {v.label}
            </option>
          ))}
        </select>
        <select className="input input--select" aria-label="Command" value={type} onChange={(e) => setType(e.target.value)}>
          <option value="">Any command</option>
          {Object.keys(COMMANDS).map((k) => (
            <option key={k} value={k}>
              {commandLabel(k)}
            </option>
          ))}
        </select>
        {device ? (
          <Button variant="ghost" icon="x" onClick={() => setDevice("")}>
            Only {forDevice?.name ?? "one device"}
          </Button>
        ) : null}
      </div>
      {list.isPending ? (
        <Loading label="Loading commands" />
      ) : list.isError ? (
        <ErrorNote error={list.error} retry={() => void list.refetch()} />
      ) : items.length === 0 ? (
        filtered ? (
          <EmptyState icon="search" title="No command matches these filters" />
        ) : (
          <EmptyState icon="terminal" title="No commands sent yet">
            <p>
              Open a device under <Link to="/devices">Devices</Link> to lock it, message it or run a script. Each command and its result is listed here.
            </p>
          </EmptyState>
        )
      ) : (
        <>
          <CommandList commands={items} index={index.map} />
          <Pagination total={list.data.total} limit={LIMIT} offset={offset} onChange={setOffset} noun="command" />
        </>
      )}
    </>
  );
}

// ---- audit ----

const AREAS = [
  { value: "", label: "Everything" },
  { value: "auth.", label: "Sign-ins" },
  { value: "devices.", label: "Devices" },
  { value: "commands.", label: "Commands" },
  { value: "groups.", label: "Groups" },
  { value: "policies.", label: "Policies" },
  { value: "enrollment_tokens.", label: "Enrollment links" },
  { value: "scripts.", label: "Scripts" },
  { value: "users.", label: "People" },
  { value: "api_tokens.", label: "API tokens" },
  { value: "settings.", label: "Settings" },
  { value: "android.", label: "Android setup" },
];

function who(e: AuditEntry): string {
  if (e.actor_name) return e.actor_type === "token" ? `${e.actor_name} (API token)` : e.actor_name;
  if (e.actor_type === "device") return "A device";
  if (e.actor_type === "system") return "Forest";
  return "Someone who was not signed in";
}

export function AuditPage() {
  useTitle("Audit log");
  const role = useRole();
  const isAdmin = roleAllows(role, "admin");
  const [area, setArea] = useParam("area");
  const [offset, setOffset] = usePage();
  const index = useDeviceIndex();
  const list = useQuery({
    queryKey: ["audit", "all", area, offset],
    queryFn: () => api.audit({ action: area || undefined, limit: LIMIT, offset }),
    placeholderData: keepPreviousData,
    enabled: isAdmin,
  });
  const items = list.data?.items ?? [];

  return (
    <>
      <PageHeader title="Audit log" lead="Who changed what, and when. Entries cannot be edited or removed from here." />
      {!isAdmin ? (
        <Note tone="info">
          <p>The audit log is for administrators. Ask one if you need to know who changed something.</p>
        </Note>
      ) : (
        <>
          <div className="toolbar">
            <select className="input input--select" aria-label="Show" value={area} onChange={(e) => setArea(e.target.value)}>
              {AREAS.map((a) => (
                <option key={a.value} value={a.value}>
                  {a.label}
                </option>
              ))}
            </select>
          </div>
          {list.isPending ? (
            <Loading label="Loading the audit log" />
          ) : list.isError ? (
            <ErrorNote error={list.error} retry={() => void list.refetch()} />
          ) : items.length === 0 ? (
            <EmptyState icon="clock" title={area ? "Nothing recorded in this area" : "Nothing recorded yet"} />
          ) : (
            <Card flush>
              <div className="tablewrap">
                <table className="table table--top">
                  <caption className="sr-only">Audit log</caption>
                  <thead>
                    <tr>
                      <th scope="col">When</th>
                      <th scope="col">Who</th>
                      <th scope="col">What</th>
                      <th scope="col" className="col-lg">
                        From
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {items.map((e) => {
                      const detail = asRecord(e.detail);
                      const type = detail && typeof detail.type === "string" ? detail.type : null;
                      const target = e.target_type === "device" && e.target_id ? index.map.get(e.target_id) : undefined;
                      return (
                        <tr key={e.id}>
                          <td className="nowrap" title={formatDateTime(e.at)}>
                            {relativeTime(e.at)}
                          </td>
                          <td>{who(e)}</td>
                          <td>
                            <span className="table__main">{actionLabel(e.action)}</span>
                            {type ? `: ${commandLabel(type)}` : ""}
                            {target ? (
                              <>
                                {" on "}
                                <Link to={`/devices/${target.id}`}>{target.name}</Link>
                              </>
                            ) : null}
                            {detail && Object.keys(detail).length > 0 ? <RawDisclosure data={detail} label="Details" /> : null}
                          </td>
                          <td className="col-lg">{e.ip ? <code>{e.ip}</code> : null}</td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
              <Pagination total={list.data.total} limit={LIMIT} offset={offset} onChange={setOffset} noun="event" />
            </Card>
          )}
        </>
      )}
    </>
  );
}
