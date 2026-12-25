import { Link, useParams } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../api/endpoints";
import type { Guide } from "../api/types";
import { arr } from "../api/types";
import { roleAllows, useCan, useRole, useTitle } from "../session";
import { Icon, Rings } from "../ui/Icon";
import { Badge, Card, CopyField, ErrorNote, LinkButton, Loading, Note, PageHeader, PlatformTag } from "../ui/core";
import { GUIDE_STATE, GuideProgress, GuideView, guideIsWaiting, guideProgress } from "../guide/GuideView";
import { QRCode } from "../guide/QR";
import { AndroidHeld } from "./AndroidHeld";
import { NotFound } from "./NotFound";

/** All guides, reloaded every few seconds while any step is waiting for something to happen. */
export function useGuides() {
  return useQuery({
    queryKey: ["guides"],
    queryFn: api.guides,
    refetchInterval: (q) => (q.state.data?.items.some((g) => guideIsWaiting(g)) ? 3000 : false),
  });
}

function useReloadAll() {
  const qc = useQueryClient();
  // A guide form can change anything (settings, certificates, links), so everything is re-read.
  return () => qc.invalidateQueries();
}

function PlatformCard({ guide }: { guide: Guide }) {
  const { done, total } = guideProgress(guide);
  const st = GUIDE_STATE[guide.state] ?? GUIDE_STATE.not_started;
  return (
    <li>
      <Link to={`/setup/${encodeURIComponent(guide.id)}`} className="pcard">
        <span className="pcard__rings">
          <Rings total={total} done={done} size={46} />
        </span>
        <span className="pcard__body">
          <span className="pcard__title">{guide.title}</span>
          <span className="pcard__platforms">
            {arr(guide.platforms).map((p) => (
              <PlatformTag key={p} platform={p} />
            ))}
          </span>
          <span className="pcard__summary">{guide.summary}</span>
        </span>
        <span className="pcard__state">
          <Badge tone={st.tone}>{st.label}</Badge>
          <span className="pcard__go">
            {guide.state === "ready" ? "Review" : guide.state === "in_progress" ? "Continue" : "Set up"}
            <Icon name="chevronRight" size={15} />
          </span>
        </span>
      </Link>
    </li>
  );
}

function PlatformPicker({ guides, heading }: { guides: Guide[]; heading?: boolean }) {
  if (guides.length === 0) return null;
  return (
    <section className="picker" aria-labelledby={heading ? "picker-h" : undefined} aria-label={heading ? undefined : "Platforms"}>
      {heading ? (
        <div className="picker__head">
          <h2 id="picker-h">What do you want to manage?</h2>
          <p className="muted">Each platform has its own short guide. Set up only the ones you need; the rest can wait.</p>
        </div>
      ) : null}
      <ul className="picker__list">
        {guides.map((g) => (
          <PlatformCard key={g.id} guide={g} />
        ))}
      </ul>
    </section>
  );
}

/** Shown inside the "first device" step: the link to open on the device. */
function FirstDeviceHelp() {
  const role = useRole();
  const tokens = useQuery({ queryKey: ["enrollment-tokens"], queryFn: api.enrollmentTokens, enabled: roleAllows(role, "operator") });
  const usable = tokens.data?.items.find((t) => !t.revoked && t.url);
  if (!tokens.data) return null;
  if (!usable) {
    return (
      <Note tone="info">
        <p>
          Create an enrollment link in the step above first. If you already have one, set the server address so the link has somewhere to point.
        </p>
      </Note>
    );
  }
  return (
    <div className="firstdevice">
      <div className="firstdevice__text">
        <CopyField label={`Enrollment link “${usable.name}”`} value={usable.url} />
        <p className="muted">
          Open it on the device you want to enroll, or scan the code with a phone or tablet. <Link to="/enrollment">Manage enrollment links</Link>
        </p>
      </div>
      <QRCode value={usable.url} size={148} label={`QR code for the enrollment link ${usable.name}`} />
    </div>
  );
}

export function SetupHome() {
  useTitle("Setup");
  const guides = useGuides();
  const reload = useReloadAll();
  const can = useCan();
  const blocked = can("admin");

  if (guides.isPending) return <Loading label="Loading setup" />;
  if (guides.isError) return <ErrorNote error={guides.error} retry={() => void guides.refetch()} />;

  const all = guides.data.items;
  const instance = all.find((g) => g.id === "instance");
  const channels = all.filter((g) => g.id !== "instance");
  const finished = instance?.state === "ready";

  return (
    <div className="setup">
      <PageHeader
        title="Setup"
        lead={
          finished
            ? "Forest is set up. This page stays here as a checklist: what is configured, what is not, and how to add another platform."
            : "Work through the steps in order. Each one checks itself off when Forest can see that it is done."
        }
      />
      {blocked ? (
        <Note tone="info">
          <p>You can read the setup guides. Changing setup needs the admin role.</p>
        </Note>
      ) : null}
      {instance ? (
        <Card className="setup__guide">
          <div className="setup__guidehead">
            <div>
              <h2>{instance.title}</h2>
              <p className="muted">{instance.summary}</p>
            </div>
            <GuideProgress guide={instance} />
          </div>
          <GuideView
            guide={instance}
            onChanged={reload}
            blocked={blocked}
            stepExtras={{
              platforms: <PlatformPicker guides={channels} />,
              first_device: instance.steps?.find((s) => s.id === "first_device")?.state === "done" ? (
                <p>
                  <LinkButton to="/devices" variant="primary" icon="device">
                    See your devices
                  </LinkButton>
                </p>
              ) : (
                <FirstDeviceHelp />
              ),
            }}
          />
        </Card>
      ) : null}
      <PlatformPicker guides={channels} heading />
    </div>
  );
}

export function SetupGuidePage() {
  const { guideId = "" } = useParams();
  const guides = useGuides();
  const reload = useReloadAll();
  const can = useCan();
  const blocked = can("admin");
  const channels = useQuery({ queryKey: ["channels"], queryFn: api.channels, staleTime: 60_000 });
  const guide = guides.data?.items.find((g) => g.id === guideId);
  useTitle(guide?.title ?? "Setup");

  if (guides.isPending) return <Loading label="Loading guide" />;
  if (guides.isError) return <ErrorNote error={guides.error} retry={() => void guides.refetch()} />;
  if (!guide) return <NotFound what="guide" />;

  const channel = channels.data?.items.find((c) => c.id === guide.id);
  const notes = arr(channel?.notes);

  return (
    <div className="setup">
      <PageHeader
        back={{ to: "/setup", label: "Setup" }}
        title={guide.title}
        lead={guide.summary}
        actions={<GuideProgress guide={guide} />}
      />
      {arr(guide.platforms).length > 0 ? (
        <p className="setup__platforms">
          <span className="muted">Manages</span>
          {arr(guide.platforms).map((p) => (
            <PlatformTag key={p} platform={p} />
          ))}
        </p>
      ) : null}
      {blocked ? (
        <Note tone="info">
          <p>You can read this guide. Changing setup needs the admin role.</p>
        </Note>
      ) : null}
      <Card className="setup__guide">
        <GuideView guide={guide} onChanged={reload} blocked={blocked} headingLevel={2} />
      </Card>
      {guide.id === "android" && !blocked ? <AndroidHeld onChanged={reload} /> : null}
      {guide.state === "ready" ? (
        <Note tone="success" title="This platform is ready">
          <p>
            Devices can enroll now. <Link to="/enrollment">Create or share an enrollment link</Link>
          </p>
        </Note>
      ) : null}
      {notes.length > 0 ? (
        <Card title="Good to know">
          <ul className="bullets">
            {notes.map((n) => (
              <li key={n}>{n}</li>
            ))}
          </ul>
        </Card>
      ) : null}
    </div>
  );
}
