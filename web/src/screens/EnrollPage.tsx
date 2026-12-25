// The public enrollment page. This is what the people whose devices are being
// enrolled see, usually on a phone, without signing in.
import { useMemo, useState } from "react";
import { useParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { api } from "../api/endpoints";
import type { EnrollmentMethod } from "../api/types";
import { arr } from "../api/types";
import { PLATFORMS, detectPlatform, platformIcon, platformLabel } from "../lib/platform";
import { useTitle } from "../session";
import { Blocks } from "../guide/Blocks";
import { Icon, Logo } from "../ui/Icon";
import { Button, Loading, cx } from "../ui/core";

const DEVICE_WORD: Record<string, string> = {
  macos: "a Mac",
  ios: "an iPhone",
  ipados: "an iPad",
  tvos: "an Apple TV",
  android: "an Android device",
  windows: "a Windows PC",
  linux: "a Linux computer",
};

export function MethodList({ methods }: { methods: EnrollmentMethod[] }) {
  if (methods.length === 0) return null;
  const [first, ...rest] = methods;
  return (
    <div className="methods">
      <section className="method" aria-labelledby={`m-${first.id}`}>
        <h2 id={`m-${first.id}`}>{first.title}</h2>
        {first.summary ? <p className="method__summary">{first.summary}</p> : null}
        <Blocks blocks={first.blocks} />
      </section>
      {rest.map((m) => (
        <details className="method method--alt" key={m.id}>
          <summary>
            <span>
              <span className="method__alt">Another way</span>
              <span className="method__alttitle">{m.title}</span>
            </span>
            <Icon name="chevronDown" size={16} />
          </summary>
          {m.summary ? <p className="method__summary">{m.summary}</p> : null}
          <Blocks blocks={m.blocks} />
        </details>
      ))}
    </div>
  );
}

function Frame({ org, children }: { org?: string; children: React.ReactNode }) {
  return (
    <div className="enroll">
      <header className="enroll__top">
        <Logo size={28} />
        <span>{org || "Forest"}</span>
      </header>
      <main className="enroll__main">{children}</main>
      <footer className="enroll__foot">Device management by Forest</footer>
    </div>
  );
}

export function EnrollPage() {
  const { secret = "" } = useParams();
  const info = useQuery({ queryKey: ["enroll", secret], queryFn: () => api.enrollmentInfo(secret), retry: 1, staleTime: 60_000 });
  const detected = useMemo(() => detectPlatform(navigator), []);
  const [chosen, setChosen] = useState<string | null>(null);
  const [picking, setPicking] = useState(false);
  useTitle("Enroll this device");

  if (info.isPending) {
    return (
      <Frame>
        <Loading label="Checking your link" />
      </Frame>
    );
  }
  if (info.isError) {
    return (
      <Frame>
        <div className="enroll__msg">
          <span className="enroll__msgicon enroll__msgicon--warn" aria-hidden="true">
            <Icon name="warning" size={26} />
          </span>
          <h1>We could not check this link</h1>
          <p>The server did not answer. Check that this device is online, then try again.</p>
          <Button variant="primary" size="lg" icon="refresh" onClick={() => void info.refetch()}>
            Try again
          </Button>
        </div>
      </Frame>
    );
  }

  const org = info.data.org_name;
  if (!info.data.valid) {
    return (
      <Frame org={org}>
        <div className="enroll__msg">
          <span className="enroll__msgicon" aria-hidden="true">
            <Icon name="unlink" size={26} />
          </span>
          <h1>This link does not work any more</h1>
          <p>It may have expired, been used as often as allowed, or been switched off. Nothing is wrong with your device.</p>
          <p>Ask the person who sent it to you for a new link.</p>
        </div>
      </Frame>
    );
  }

  const methods = arr(info.data.methods);
  const available = PLATFORMS.filter((p) => methods.some((m) => arr(m.platforms).includes(p)));
  if (available.length === 0) {
    return (
      <Frame org={org}>
        <div className="enroll__msg">
          <span className="enroll__msgicon" aria-hidden="true">
            <Icon name="clock" size={26} />
          </span>
          <h1>Enrollment is not ready yet</h1>
          <p>{org} has not finished setting up device management. Your link is fine; try it again later, or tell the person who sent it.</p>
        </div>
      </Frame>
    );
  }

  const platform = chosen ?? (detected && available.includes(detected) ? detected : null);
  const mine = platform ? methods.filter((m) => arr(m.platforms).includes(platform)) : [];
  const showPicker = picking || !platform;

  return (
    <Frame org={org}>
      <h1 className="enroll__title">Set up this device for {org}</h1>
      {platform && !showPicker ? (
        <p className="enroll__detected">
          <Icon name={platformIcon(platform)} />
          <span>
            {chosen ? "Showing steps for" : "This looks like"} <strong>{chosen ? platformLabel(platform) : (DEVICE_WORD[platform] ?? platformLabel(platform))}</strong>.
          </span>
          {available.length > 1 ? (
            <button type="button" className="linkbtn" onClick={() => setPicking(true)}>
              Not right?
            </button>
          ) : null}
        </p>
      ) : null}
      {!platform && detected ? (
        <p className="enroll__detected enroll__detected--miss">
          <Icon name="info" />
          <span>
            This looks like {DEVICE_WORD[detected] ?? platformLabel(detected)}, which {org} does not enroll with this link. If that is wrong, choose your device below.
          </span>
        </p>
      ) : null}
      {showPicker ? (
        <fieldset className="enroll__picker">
          <legend>Which device are you setting up?</legend>
          <div className="enroll__options">
            {available.map((p) => (
              <button
                key={p}
                type="button"
                className={cx("enroll__option", platform === p && "enroll__option--on")}
                aria-pressed={platform === p}
                onClick={() => {
                  setChosen(p);
                  setPicking(false);
                }}
              >
                <Icon name={platformIcon(p)} size={22} />
                <span>{platformLabel(p)}</span>
              </button>
            ))}
          </div>
        </fieldset>
      ) : null}
      {platform ? <MethodList key={platform} methods={mine} /> : null}
    </Frame>
  );
}
