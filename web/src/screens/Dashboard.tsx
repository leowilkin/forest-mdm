// The first screen after sign-in: how the fleet is doing and what needs a look.
import { Link } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { api } from "../api/endpoints";
import { arr } from "../api/types";
import { GuideProgress, guideProgress } from "../guide/GuideView";
import { actionLabel, commandLabel } from "../lib/labels";
import { formatDateTime, plural, relativeTime } from "../lib/format";
import { PLATFORMS, platformIcon, platformLabel } from "../lib/platform";
import { roleAllows, useMe, useRole, useTitle } from "../session";
import { Icon } from "../ui/Icon";
import { Card, EmptyState, ErrorNote, LinkButton, Loading, PageHeader } from "../ui/core";
import { useGuides } from "./Setup";
import { CommandList } from "./commands";
import { ComplianceBadge, DeviceName, Presence, asRecord, useDeviceIndex } from "./shared";

const WEEK = 7 * 24 * 3600 * 1000;

function Figure({ value, label, to, tone }: { value: number; label: string; to: string; tone?: "ok" | "bad" | "muted" }) {
  return (
    <Link to={to} className={"figure" + (tone ? ` figure--${tone}` : "")}>
      <span className="figure__value">{value.toLocaleString("en")}</span>
      <span className="figure__label">{label}</span>
    </Link>
  );
}

function SetupCard() {
  const guides = useGuides();
  const instance = guides.data?.items.find((g) => g.id === "instance");
  if (!instance) return null;
  const { done, total } = guideProgress(instance);
  if (done >= total) return null;
  const next = arr(instance.steps).find((s) => s.state !== "done" && !s.optional);
  return (
    <Card className="setupcard">
      <GuideProgress guide={instance} size={52} />
      <div className="setupcard__text">
        <h2 className="card__title">Setup is not finished</h2>
        <p className="muted">{next ? `Next: ${next.title}.` : `${done} of ${total} steps done.`}</p>
      </div>
      <LinkButton to="/setup" variant="primary">
        Continue setup
      </LinkButton>
    </Card>
  );
}

export function Dashboard() {
  useTitle("Overview");
  const me = useMe();
  const role = useRole();
  const isAdmin = roleAllows(role, "admin");
  const summary = useQuery({ queryKey: ["devices", "summary"], queryFn: api.deviceSummary, refetchInterval: 15_000 });
  const failing = useQuery({ queryKey: ["devices", "attention", "compliance"], queryFn: () => api.devices({ compliant: false, status: "enrolled", limit: 6 }), refetchInterval: 30_000 });
  const stale = useQuery({ queryKey: ["devices", "attention", "stale"], queryFn: () => api.devices({ status: "enrolled", sort: "last_seen", limit: 6 }), refetchInterval: 30_000 });
  const audit = useQuery({ queryKey: ["audit", "recent"], queryFn: () => api.audit({ limit: 8 }), enabled: isAdmin, refetchInterval: 30_000 });
  const cmds = useQuery({ queryKey: ["commands", "recent"], queryFn: () => api.commands({ limit: 6 }), enabled: !isAdmin, refetchInterval: 15_000 });
  const index = useDeviceIndex();

  if (summary.isPending) return <Loading label="Loading the overview" />;
  if (summary.isError) return <ErrorNote error={summary.error} retry={() => void summary.refetch()} />;
  const s = summary.data;
  const first = (me.data?.name ?? "").split(" ")[0];

  if (s.total === 0) {
    return (
      <>
        <PageHeader title={first ? `Welcome, ${first}` : "Welcome"} lead="Forest is running. There are no devices in it yet." />
        <div className="stack stack--lg">
          <SetupCard />
          <EmptyState
            icon="device"
            title="Enroll your first device"
            actions={
              <>
                <LinkButton to="/enrollment" variant="primary">
                  Create an enrollment link
                </LinkButton>
                <LinkButton to="/setup">Open the setup guide</LinkButton>
              </>
            }
          >
            <p>Make a link, open it on the computer or phone you want to manage, and follow the steps it shows. The device appears here within a minute.</p>
          </EmptyState>
        </div>
      </>
    );
  }

  const enrolled = s.by_status?.enrolled ?? 0;
  const unknown = Math.max(0, enrolled - s.compliant - s.non_compliant);
  const platforms = PLATFORMS.filter((p) => (s.by_platform?.[p] ?? 0) > 0).sort((a, b) => (s.by_platform?.[b] ?? 0) - (s.by_platform?.[a] ?? 0));
  const max = Math.max(1, ...platforms.map((p) => s.by_platform?.[p] ?? 0));
  const now = Date.now();
  const quiet = (stale.data?.items ?? []).filter((d) => !d.last_seen_at || now - new Date(d.last_seen_at).getTime() > WEEK);
  const notCompliant = failing.data?.items ?? [];
  const pending = s.by_status?.pending ?? 0;

  return (
    <>
      <PageHeader title="Overview" lead={`${plural(s.total, "device")} in Forest, ${s.online} online right now.`} />
      <div className="stack stack--lg">
        <SetupCard />

        <section className="figures" aria-label="Fleet summary">
          <Figure value={enrolled} label="Enrolled devices" to="/devices?status=enrolled" />
          <Figure value={s.online} label="Online now" to="/devices?sort=-last_seen" />
          <Figure value={s.compliant} label="Compliant" to="/devices?compliant=yes" tone="ok" />
          <Figure value={s.non_compliant} label="Not compliant" to="/devices?compliant=no" tone={s.non_compliant > 0 ? "bad" : "muted"} />
        </section>

        <div className="grid2">
          <Card title="By platform">
            <ul className="bars">
              {platforms.map((p) => {
                const n = s.by_platform?.[p] ?? 0;
                return (
                  <li key={p}>
                    <Link to={`/devices?platform=${p}`} className="bars__row">
                      <span className="bars__name">
                        <Icon name={platformIcon(p)} />
                        {platformLabel(p)}
                      </span>
                      <span className="bars__track" aria-hidden="true">
                        <span className="bars__fill" style={{ width: `${(n / max) * 100}%` }} />
                      </span>
                      <span className="bars__n">{n}</span>
                    </Link>
                  </li>
                );
              })}
            </ul>
          </Card>

          <Card title="Compliance">
            {enrolled === 0 ? (
              <p className="muted">No enrolled devices to check.</p>
            ) : (
              <>
                <div className="split" role="img" aria-label={`${s.compliant} compliant, ${s.non_compliant} not compliant, ${unknown} without a result`}>
                  {s.compliant > 0 ? <span className="split__part split__part--ok" style={{ flexGrow: s.compliant }} /> : null}
                  {s.non_compliant > 0 ? <span className="split__part split__part--bad" style={{ flexGrow: s.non_compliant }} /> : null}
                  {unknown > 0 ? <span className="split__part split__part--none" style={{ flexGrow: unknown }} /> : null}
                </div>
                <ul className="legend">
                  <li>
                    <span className="legend__key legend__key--ok" aria-hidden="true" />
                    <Link to="/devices?compliant=yes">{s.compliant} compliant</Link>
                  </li>
                  <li>
                    <span className="legend__key legend__key--bad" aria-hidden="true" />
                    <Link to="/devices?compliant=no">{s.non_compliant} not compliant</Link>
                  </li>
                  <li>
                    <span className="legend__key legend__key--none" aria-hidden="true" />
                    {unknown} without a result yet
                  </li>
                </ul>
                {s.compliant + s.non_compliant === 0 ? (
                  <p className="muted">
                    Devices get a result once a policy is assigned to them. <Link to="/policies">Create a policy</Link> to start checking.
                  </p>
                ) : null}
              </>
            )}
          </Card>
        </div>

        <Card title="Needs attention" flush>
          {notCompliant.length === 0 && quiet.length === 0 && pending === 0 ? (
            <p className="card__empty">
              <Icon name="check" size={16} /> Nothing needs you right now: no device is failing a policy and all have checked in this week.
            </p>
          ) : (
            <ul className="attention">
              {pending > 0 ? (
                <li>
                  <span className="attention__why">Waiting for approval</span>
                  <Link to="/devices?status=pending">{plural(pending, "device")} waiting to finish enrolling</Link>
                </li>
              ) : null}
              {notCompliant.map((d) => (
                <li key={"c" + d.id}>
                  <DeviceName device={d} />
                  <ComplianceBadge compliant={false} />
                  <Link to={`/devices/${d.id}?tab=policies`} className="attention__go">
                    See what failed
                  </Link>
                </li>
              ))}
              {quiet.map((d) => (
                <li key={"q" + d.id}>
                  <DeviceName device={d} />
                  <Presence device={d} />
                  <span className="attention__go muted">Not heard from in over a week</span>
                </li>
              ))}
            </ul>
          )}
          {(failing.data?.total ?? 0) > notCompliant.length ? (
            <p className="card__more">
              <Link to="/devices?compliant=no">See all {failing.data?.total} devices that are not compliant</Link>
            </p>
          ) : null}
        </Card>

        {isAdmin ? (
          <Card title="Recent activity" actions={<Link to="/audit">Audit log</Link>} flush>
            {audit.isPending ? <Loading /> : null}
            {audit.isError ? <ErrorNote error={audit.error} /> : null}
            <ul className="timeline">
              {(audit.data?.items ?? []).map((e) => {
                const detail = asRecord(e.detail);
                const type = detail && typeof detail.type === "string" ? detail.type : null;
                const target = e.target_type === "device" && e.target_id ? index.map.get(e.target_id) : undefined;
                return (
                  <li key={e.id}>
                    <span className="timeline__dot" aria-hidden="true" />
                    <div>
                      <p>
                        <strong>{actionLabel(e.action)}</strong>
                        {type ? `: ${commandLabel(type)}` : ""}
                        {target ? (
                          <>
                            {" on "}
                            <Link to={`/devices/${target.id}`}>{target.name}</Link>
                          </>
                        ) : null}
                      </p>
                      <p className="muted">
                        {e.actor_name || (e.actor_type === "device" ? "A device" : "Forest")}, <span title={formatDateTime(e.at)}>{relativeTime(e.at)}</span>
                      </p>
                    </div>
                  </li>
                );
              })}
            </ul>
          </Card>
        ) : (
          <Card title="Recent commands" actions={<Link to="/commands">All commands</Link>}>
            {cmds.isPending ? <Loading /> : null}
            {cmds.data && cmds.data.items.length === 0 ? <p className="muted">No commands have been sent yet.</p> : null}
            {cmds.data && cmds.data.items.length > 0 ? <CommandList commands={cmds.data.items} index={index.map} /> : null}
          </Card>
        )}
      </div>
    </>
  );
}
