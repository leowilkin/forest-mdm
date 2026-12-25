// Pieces several screens share: device state badges, the device picker and
// lookups that turn ids into names.
import { useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { api } from "../api/endpoints";
import type { Device } from "../api/types";
import { DEVICE_STATUS } from "../lib/labels";
import { relativeTime } from "../lib/format";
import { platformIcon, platformLabel } from "../lib/platform";
import { useDebounced } from "../session";
import { Dialog } from "../ui/Dialog";
import { Icon } from "../ui/Icon";
import { Badge, Button, ErrorNote, Loading, cx } from "../ui/core";

export function ComplianceBadge({ compliant }: { compliant: boolean | null | undefined }) {
  if (compliant === true) return <Badge tone="ok">Compliant</Badge>;
  if (compliant === false) return <Badge tone="bad">Not compliant</Badge>;
  return <Badge tone="muted">No result yet</Badge>;
}

/** Online, or when the device was last seen; unenrolled and pending devices say so instead. */
export function Presence({ device }: { device: Pick<Device, "online" | "last_seen_at" | "status"> }) {
  if (device.status !== "enrolled") {
    const st = DEVICE_STATUS[device.status] ?? { label: device.status, tone: "muted" as const };
    return <Badge tone={st.tone}>{st.label}</Badge>;
  }
  if (device.online) return <Badge tone="ok">Online</Badge>;
  return (
    <span className="presence">
      <span className="presence__dot" aria-hidden="true" />
      {device.last_seen_at ? `Seen ${relativeTime(device.last_seen_at)}` : "Never seen"}
    </span>
  );
}

export function DeviceName({ device, link = true }: { device: Pick<Device, "id" | "name" | "platform">; link?: boolean }) {
  const body = (
    <>
      <Icon name={platformIcon(device.platform)} />
      <span>{device.name}</span>
    </>
  );
  return link ? (
    <Link to={`/devices/${device.id}`} className="devname">
      {body}
    </Link>
  ) : (
    <span className="devname">{body}</span>
  );
}

/** Every device by id (up to the API's page limit), for screens that only have ids. */
export function useDeviceIndex() {
  const q = useQuery({ queryKey: ["devices", "index"], queryFn: () => api.devices({ limit: 1000 }), staleTime: 30_000 });
  const map = useMemo(() => new Map((q.data?.items ?? []).map((d) => [d.id, d])), [q.data]);
  return { map, loaded: q.isSuccess };
}

export function DeviceRef({ id, index }: { id: string; index: Map<string, Device> }) {
  const d = index.get(id);
  if (!d) return <span className="muted">Deleted device</span>;
  return <DeviceName device={d} />;
}

export function useGroups() {
  return useQuery({ queryKey: ["groups"], queryFn: api.groups, staleTime: 15_000 });
}

export function useTeams() {
  return useQuery({ queryKey: ["teams"], queryFn: api.teams, staleTime: 15_000 });
}

/** Who a device belongs to: its person, else its own team, else the older free-text label. */
export function ownerOf(d: Device): string {
  return d.person?.name || (d.team ? `${d.team.name} (team)` : "") || d.assigned_user || "";
}

/** A dialog to choose devices by searching, for adding to groups and running scripts. */
export function DevicePicker({
  open,
  onClose,
  title,
  confirmLabel,
  onConfirm,
  exclude,
  platforms,
}: {
  open: boolean;
  onClose: () => void;
  title: string;
  confirmLabel: string;
  onConfirm: (ids: string[]) => Promise<unknown>;
  exclude?: Set<string>;
  platforms?: string[];
}) {
  const [q, setQ] = useState("");
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const term = useDebounced(q.trim(), 200);
  const list = useQuery({
    queryKey: ["devices", "picker", term],
    queryFn: () => api.devices({ search: term, limit: 50, sort: "name", status: "enrolled" }),
    enabled: open,
    placeholderData: (prev) => prev,
  });
  const items = (list.data?.items ?? []).filter((d) => !exclude?.has(d.id) && (!platforms?.length || platforms.includes(d.platform)));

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
            blocked={picked.size === 0 ? "Choose at least one device" : null}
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
        <input className="input" type="search" placeholder="Search by name, serial, model or owner" aria-label="Search devices" value={q} onChange={(e) => setQ(e.target.value)} autoFocus />
      </div>
      {list.isPending ? <Loading label="Loading devices" /> : null}
      {list.isError ? <ErrorNote error={list.error} retry={() => void list.refetch()} /> : null}
      {list.data && items.length === 0 ? <p className="muted">{term ? `No enrolled device matches “${term}”.` : "There are no other enrolled devices to choose from."}</p> : null}
      <ul className="picklist">
        {items.map((d) => (
          <li key={d.id}>
            <label className={cx("pickrow", picked.has(d.id) && "pickrow--on")}>
              <input type="checkbox" className="check" checked={picked.has(d.id)} onChange={() => toggle(d.id)} />
              <Icon name={platformIcon(d.platform)} />
              <span className="pickrow__name">{d.name}</span>
              <span className="pickrow__hint">{[platformLabel(d.platform), ownerOf(d)].filter(Boolean).join(", ")}</span>
            </label>
          </li>
        ))}
      </ul>
      {error ? <ErrorNote error={error} /> : null}
    </Dialog>
  );
}

export function asRecord(v: unknown): Record<string, unknown> | null {
  return v && typeof v === "object" && !Array.isArray(v) ? (v as Record<string, unknown>) : null;
}
