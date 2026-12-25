// Enrollment links: one link works on every platform and shows that device's steps.
import { useEffect, useState } from "react";
import type { FormEvent } from "react";
import { Link } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { fieldsOf } from "../api/client";
import { api } from "../api/endpoints";
import type { EnrollmentToken } from "../api/types";
import { QRCode } from "../guide/QR";
import { formatDate, relativeTime } from "../lib/format";
import { useCan, useTitle } from "../session";
import { ConfirmDialog, Dialog } from "../ui/Dialog";
import { Menu } from "../ui/Menu";
import { useToast } from "../ui/Toast";
import { Badge, Button, CopyButton, CopyField, EmptyState, ErrorNote, LinkButton, Loading, Note, PageHeader } from "../ui/core";
import { SelectField, TextField } from "../ui/form";
import { useDeviceIndex, useGroups } from "./shared";

export type LinkState = "active" | "revoked" | "expired" | "used";

export function linkState(t: Pick<EnrollmentToken, "revoked" | "expires_at" | "max_uses" | "uses">, now = Date.now()): LinkState {
  if (t.revoked) return "revoked";
  if (t.expires_at && new Date(t.expires_at).getTime() <= now) return "expired";
  if (t.max_uses > 0 && t.uses >= t.max_uses) return "used";
  return "active";
}

const STATE: Record<LinkState, { label: string; tone: "ok" | "muted" | "warn" }> = {
  active: { label: "Working", tone: "ok" },
  revoked: { label: "Revoked", tone: "muted" },
  expired: { label: "Expired", tone: "muted" },
  used: { label: "Used up", tone: "muted" },
};

function CreateDialog({ open, onClose }: { open: boolean; onClose: (t?: EnrollmentToken) => void }) {
  const groups = useGroups();
  const qc = useQueryClient();
  const [name, setName] = useState("");
  const [groupId, setGroupId] = useState("");
  const [maxUses, setMaxUses] = useState("");
  const [days, setDays] = useState("30");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const staticGroups = (groups.data?.items ?? []).filter((g) => !g.dynamic && !g.builtin);

  useEffect(() => {
    if (open) {
      setName("");
      setGroupId("");
      setMaxUses("");
      setDays("30");
      setError(null);
    }
  }, [open]);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      const t = await api.createEnrollmentToken({
        name: name.trim(),
        group_id: groupId || undefined,
        max_uses: Number.parseInt(maxUses, 10) > 0 ? Number.parseInt(maxUses, 10) : undefined,
        expires_in_days: Number.parseInt(days, 10) > 0 ? Number.parseInt(days, 10) : undefined,
      });
      await qc.invalidateQueries({ queryKey: ["enrollment-tokens"] });
      onClose(t);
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
      title="New enrollment link"
      onSubmit={(e) => void submit(e)}
      footer={
        <>
          <Button onClick={() => onClose()}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            Create link
          </Button>
        </>
      }
    >
      <TextField label="Name" value={name} onChange={(e) => setName(e.target.value)} error={fe.name} required autoFocus placeholder="Front office laptops" help="Only you see this. It helps you tell links apart later." />
      <SelectField
        label="Add devices to a group"
        optional
        value={groupId}
        onChange={(e) => setGroupId(e.target.value)}
        error={fe.group_id}
        options={[{ value: "", label: "No group" }, ...staticGroups.map((g) => ({ value: g.id, label: g.name }))]}
        help="Devices that enroll with this link join the group straight away, so its policies apply from the start."
      />
      <div className="formgrid formgrid--2">
        <TextField label="Stops working after (days)" optional type="number" inputMode="numeric" min={0} value={days} onChange={(e) => setDays(e.target.value)} error={fe.expires_in_days} help="Empty means it never expires." />
        <TextField label="Number of devices" optional type="number" inputMode="numeric" min={0} value={maxUses} onChange={(e) => setMaxUses(e.target.value)} error={fe.max_uses} help="Empty means no limit." />
      </div>
      <Note tone="info">
        <p>Anyone with the link can enroll a device. A short life and a device limit keep a forwarded link from being reused.</p>
      </Note>
      {error && Object.keys(fe).length === 0 ? <ErrorNote error={error} /> : null}
    </Dialog>
  );
}

function ShareDialog({ token, onClose }: { token: EnrollmentToken | null; onClose: () => void }) {
  if (!token) return null;
  return (
    <Dialog open onClose={onClose} title={token.name} footer={<Button variant="primary" onClick={onClose}>Done</Button>}>
      {token.url ? (
        <>
          <p>Open this link on the device you want to enroll. It shows the right steps for that device.</p>
          <CopyField label="Enrollment link" value={token.url} />
          <div className="gqr">
            <QRCode value={token.url} label={`QR code for the enrollment link ${token.name}`} />
            <p className="muted">For phones and tablets, scan this with the camera.</p>
          </div>
          <p>
            <a href={token.url} target="_blank" rel="noreferrer">
              Preview the page devices will see
            </a>
          </p>
        </>
      ) : (
        <Note tone="warning" title="Set the server address first">
          <p>
            Forest does not know the address devices should use to reach it, so it cannot build the link. Set it under <Link to="/settings/general">Settings</Link>, then come back.
          </p>
        </Note>
      )}
    </Dialog>
  );
}

export function EnrollmentPage() {
  useTitle("Enrollment");
  const can = useCan();
  const qc = useQueryClient();
  const toast = useToast();
  const viewerBlocked = can("operator");
  const tokens = useQuery({ queryKey: ["enrollment-tokens"], queryFn: api.enrollmentTokens, enabled: !viewerBlocked, refetchInterval: 20_000 });
  const groups = useGroups();
  const devices = useDeviceIndex();
  const [creating, setCreating] = useState(false);
  const [sharing, setSharing] = useState<EnrollmentToken | null>(null);
  const [revoking, setRevoking] = useState<EnrollmentToken | null>(null);
  const [deleting, setDeleting] = useState<EnrollmentToken | null>(null);

  const groupName = (id?: string) => (groups.data?.items ?? []).find((g) => g.id === id)?.name;
  const items = tokens.data?.items ?? [];

  return (
    <>
      <PageHeader
        title="Enrollment"
        lead="A device joins Forest by opening an enrollment link. One link works for every platform."
        actions={
          <Button variant="primary" icon="plus" blocked={can("admin")} onClick={() => setCreating(true)}>
            New link
          </Button>
        }
      />
      {viewerBlocked ? (
        <Note tone="info">
          <p>Enrollment links let anyone who has them add a device, so viewers cannot see them. Ask an administrator for a link.</p>
        </Note>
      ) : tokens.isPending ? (
        <Loading label="Loading links" />
      ) : tokens.isError ? (
        <ErrorNote error={tokens.error} retry={() => void tokens.refetch()} />
      ) : items.length === 0 ? (
        <EmptyState
          icon="link"
          title="No enrollment links yet"
          actions={
            <>
              <Button variant="primary" blocked={can("admin")} onClick={() => setCreating(true)}>
                Create a link
              </Button>
              <LinkButton to="/setup">Check setup first</LinkButton>
            </>
          }
        >
          <p>Create a link, then open it on a device or send it to the person who uses it. The page it opens walks them through enrolling.</p>
        </EmptyState>
      ) : (
        <ul className="links">
          {items.map((t) => {
            const state = linkState(t);
            const st = STATE[state];
            const forDevice = t.device_id ? devices.map.get(t.device_id) : undefined;
            const canShare = state === "active" && Boolean(t.secret);
            return (
              <li key={t.id} className={"linkrow" + (state === "active" ? "" : " linkrow--off")}>
                <div className="linkrow__main">
                  <p className="linkrow__name">
                    {t.name} <Badge tone={st.tone}>{st.label}</Badge>
                  </p>
                  <p className="muted">
                    {t.device_id ? (
                      <>
                        Made for {forDevice ? <Link to={`/devices/${forDevice.id}`}>{forDevice.name}</Link> : "one device"} only.{" "}
                      </>
                    ) : null}
                    {t.max_uses > 0 ? `${t.uses} of ${t.max_uses} uses` : `Used ${t.uses} ${t.uses === 1 ? "time" : "times"}, no limit`}
                    {t.expires_at ? (state === "expired" ? `, expired ${relativeTime(t.expires_at)}` : `, works until ${formatDate(t.expires_at)}`) : ", never expires"}
                    {groupName(t.group_id) ? `, adds devices to ${groupName(t.group_id)}` : ""}
                    {t.created_by ? `. Created by ${t.created_by} ${relativeTime(t.created_at)}` : ""}
                  </p>
                  {canShare && t.url ? <code className="linkrow__url">{t.url}</code> : null}
                  {state === "active" && !t.secret ? <p className="muted">Only administrators can see and share a link made for one device.</p> : null}
                </div>
                <div className="linkrow__actions">
                  {canShare ? (
                    <>
                      {t.url ? <CopyButton value={t.url} label="Copy link" /> : null}
                      <Button size="sm" icon="qr" onClick={() => setSharing(t)}>
                        Show QR code
                      </Button>
                    </>
                  ) : null}
                  <Menu
                    label={`More actions for ${t.name}`}
                    icon="more"
                    iconOnly
                    variant="ghost"
                    items={[
                      ...(state === "active" ? [{ id: "revoke", label: "Stop this link working", icon: "unlink" as const, blocked: can("admin"), onSelect: () => setRevoking(t) }] : []),
                      { id: "delete", label: "Delete", icon: "trash" as const, danger: true, blocked: can("admin"), onSelect: () => setDeleting(t) },
                    ]}
                  />
                </div>
              </li>
            );
          })}
        </ul>
      )}

      <CreateDialog
        open={creating}
        onClose={(t) => {
          setCreating(false);
          if (t) setSharing(t);
        }}
      />
      <ShareDialog token={sharing} onClose={() => setSharing(null)} />
      <ConfirmDialog
        open={revoking !== null}
        onClose={() => setRevoking(null)}
        title={`Stop the link ${revoking?.name ?? ""} working?`}
        confirmLabel="Revoke link"
        danger
        onConfirm={async () => {
          if (!revoking) return;
          await api.revokeEnrollmentToken(revoking.id);
          await qc.invalidateQueries({ queryKey: ["enrollment-tokens"] });
          toast.ok("Link revoked");
        }}
      >
        <p>Nobody can enroll with it any more. Devices that already enrolled with it stay enrolled.</p>
      </ConfirmDialog>
      <ConfirmDialog
        open={deleting !== null}
        onClose={() => setDeleting(null)}
        title={`Delete the link ${deleting?.name ?? ""}?`}
        confirmLabel="Delete link"
        danger
        onConfirm={async () => {
          if (!deleting) return;
          await api.deleteEnrollmentToken(deleting.id);
          await qc.invalidateQueries({ queryKey: ["enrollment-tokens"] });
          toast.ok("Link deleted");
        }}
      >
        <p>The link stops working and disappears from this list. Devices that already enrolled with it stay enrolled.</p>
      </ConfirmDialog>
    </>
  );
}
