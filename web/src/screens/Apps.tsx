// The app library: upload iPhone, iPad, Android and Mac apps, see their versions, and
// see which devices have which version.
import { useRef, useState } from "react";
import type { ChangeEvent, ReactNode } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError, API_BASE, errorFromResponse, messageOf } from "../api/client";
import { api } from "../api/endpoints";
import type { App, AppInstall, AppItem, AppUpload, AppVersion, Platform } from "../api/types";
import { arr } from "../api/types";
import { formatBytes, formatDate, plural, relativeTime } from "../lib/format";
import { platformList } from "../lib/platform";
import { useCan, useTitle } from "../session";
import { ConfirmDialog, Dialog } from "../ui/Dialog";
import { useToast } from "../ui/Toast";
import { Badge, Button, Card, EmptyState, ErrorNote, Facts, Loading, Note, PageHeader } from "../ui/core";
import { TextField } from "../ui/form";
import { NotFound } from "./NotFound";
import { DeviceRef, useDeviceIndex } from "./shared";

const INSTALL_STATUS: Record<string, { label: string; tone: "ok" | "warn" | "bad" | "muted" | "info" }> = {
  installed: { label: "Installed", tone: "ok" },
  installing: { label: "Installing", tone: "info" },
  failed: { label: "Failed", tone: "bad" },
};

const DISTRIBUTION: Record<string, string> = {
  enterprise: "Enterprise (in-house): installs on any device",
  ad_hoc: "Ad Hoc: installs only on the devices in its profile",
  development: "Development: installs only on the devices in its profile",
  release: "Release key",
  debug: "Android debug key: fine for testing",
  developer_id: "Developer ID Installer: Macs install it, also over MDM",
  app_store: "Mac App Store submission: Macs do not install it outside the App Store",
  apple: "Apple",
  other: "A certificate that is not a Developer ID Installer certificate",
  untrusted: "A certificate Apple did not issue: Macs refuse it over MDM",
};

/** What the administrator says about a Mac disk image Forest cannot read. */
type AppDetails = { identifier: string; version: string; build: string; name: string };

/** Sends a file as the raw request body, reporting progress, the way apps.upload expects it. */
function uploadApp(file: File, onProgress: (fraction: number) => void, details?: AppDetails): Promise<AppUpload> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    const q = new URLSearchParams({ filename: file.name });
    if (details) {
      for (const [k, v] of Object.entries(details)) if (v.trim()) q.set(k, v.trim());
    }
    xhr.open("POST", `${API_BASE}/apps/upload?${q.toString()}`);
    xhr.withCredentials = true;
    xhr.setRequestHeader("X-Forest-Request", "1");
    xhr.setRequestHeader("Content-Type", "application/octet-stream");
    xhr.setRequestHeader("Accept", "application/json");
    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable) onProgress(e.loaded / e.total);
    };
    xhr.onerror = () => reject(new ApiError(0, "network", "The upload stopped: the server could not be reached. Check your connection and try again."));
    xhr.onload = () => {
      const res = new Response(xhr.responseText, { status: xhr.status, headers: { "Content-Type": "application/json" } });
      if (xhr.status >= 200 && xhr.status < 300) {
        resolve(JSON.parse(xhr.responseText) as AppUpload);
      } else {
        void errorFromResponse(res).then(reject);
      }
    };
    xhr.send(file);
  });
}

function UploadButton({ label = "Upload an app", variant = "primary" }: { label?: string; variant?: "primary" | "secondary" }) {
  const can = useCan();
  const qc = useQueryClient();
  const toast = useToast();
  const navigate = useNavigate();
  const input = useRef<HTMLInputElement>(null);
  const [progress, setProgress] = useState<number | null>(null);
  const [name, setName] = useState("");
  const [error, setError] = useState<unknown>(null);
  // A Mac disk image Forest could not read: the file waits here while the administrator fills in its details.
  const [asking, setAsking] = useState<{ file: File; reason: string } | null>(null);
  const [details, setDetails] = useState<AppDetails>({ identifier: "", version: "", build: "", name: "" });

  const send = async (file: File, d?: AppDetails) => {
    setName(file.name);
    setError(null);
    setProgress(0);
    try {
      const r = await uploadApp(file, setProgress, d);
      await qc.invalidateQueries({ queryKey: ["apps"] });
      toast.ok(`${r.app.name} ${r.version.label} is in the library`);
      setProgress(null);
      setAsking(null);
      navigate(`/apps/${r.app.id}`);
    } catch (err) {
      setProgress(null);
      if (err instanceof ApiError && err.code === "details_needed") {
        setDetails({ identifier: "", version: "", build: "", name: file.name.replace(/\.dmg$/i, "") });
        setAsking({ file, reason: err.message });
        return;
      }
      setError(err);
    }
  };

  const pick = (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (file) void send(file);
  };

  return (
    <>
      <input ref={input} type="file" accept=".ipa,.apk,.pkg,.mpkg,.dmg" hidden onChange={pick} aria-label="App file" />
      <Button variant={variant} icon="upload" blocked={can("admin")} busy={progress !== null} onClick={() => input.current?.click()}>
        {label}
      </Button>
      <Dialog open={progress !== null} onClose={() => undefined} title={`Uploading ${name}`} size="sm">
        <progress className="upload-progress" max={1} value={progress ?? 0} aria-label={`Upload of ${name}`} />
        <p className="muted">{Math.round((progress ?? 0) * 100)}% sent. Keep this page open. Forest checks the app once the upload finishes.</p>
      </Dialog>
      <Dialog open={error !== null} onClose={() => setError(null)} title={`${name} was not added`} size="sm" footer={<Button variant="primary" onClick={() => setError(null)}>Close</Button>}>
        <p>{messageOf(error)}</p>
      </Dialog>
      <Dialog
        open={asking !== null && progress === null}
        onClose={() => setAsking(null)}
        title={`What is in ${asking?.file.name ?? "the image"}?`}
        size="sm"
        onSubmit={(e) => {
          e.preventDefault();
          if (asking) void send(asking.file, details);
        }}
        footer={
          <>
            <Button onClick={() => setAsking(null)}>Cancel</Button>
            <Button type="submit" variant="primary">
              Upload again
            </Button>
          </>
        }
      >
        <p>{asking?.reason}</p>
        <p className="muted">Open the image on a Mac and read the app&apos;s Contents/Info.plist, or run <code className="mono">mdls -name kMDItemCFBundleIdentifier -name kMDItemVersion</code> on the app. The Forest agent checks these against the app it installs.</p>
        <TextField label="Bundle identifier" value={details.identifier} onChange={(e) => setDetails({ ...details, identifier: e.target.value })} required autoFocus placeholder="com.example.app" help="CFBundleIdentifier" />
        <TextField label="Version" value={details.version} onChange={(e) => setDetails({ ...details, version: e.target.value })} required placeholder="1.2" help="CFBundleShortVersionString" />
        <TextField label="Build" value={details.build} onChange={(e) => setDetails({ ...details, build: e.target.value })} help="CFBundleVersion, if it differs from the version. Optional." />
        <TextField label="Name" value={details.name} onChange={(e) => setDetails({ ...details, name: e.target.value })} help="Shown in Forest. Optional." />
      </Dialog>
    </>
  );
}

/** What a Mac package or disk image installs, and how it gets onto Macs. */
function MacFacts({ app, latest }: { app: App; latest: AppVersion | null | undefined }) {
  const mac = latest?.mac;
  const image = mac?.image;
  const apps = arr(mac?.apps);
  const viaMDM = app.kind === "pkg" && latest?.signing?.distribution === "developer_id" && apps.length > 0;
  const rows: [string, ReactNode][] = [
    ["Version", latest?.label ?? "None"],
    ["Identifier", app.identifier],
    ["Needs at least", latest?.min_os ? `macOS ${latest.min_os}` : "Not stated"],
    ["Installs", apps.length ? apps.map((a) => `${a.path} (${a.label})`).join(", ") : "No app in /Applications"],
  ];
  if (image) {
    rows.push(["From the image", image.read ? `${image.kind === "pkg" ? "Package" : "App"} ${image.path}` : "Not read by Forest: the agent finds the app or package when it opens the image"]);
  }
  if (arr(mac?.packages).length) rows.push(["Package receipts", arr(mac?.packages).join(", ")]);
  if (app.kind === "pkg" || latest?.signing) {
    rows.push(["Signed with", latest?.signing ? (DISTRIBUTION[latest.signing.distribution] ?? latest.signing.distribution) : "Not signed"]);
    if (latest?.signing?.team) rows.push(["Signed by", `${latest.signing.team}${latest.signing.team_id ? ` (${latest.signing.team_id})` : ""}`]);
  }
  return (
    <>
      <Facts rows={rows} />
      <p className="muted">
        The <Link to="/setup/agent">Forest agent</Link> installs this on Macs it runs on and checks it every hour.{" "}
        {viaMDM
          ? "Macs managed only by MDM install it too; macOS does not report install errors to MDM, so Forest checks the app's version afterwards."
          : app.kind === "dmg"
            ? "MDM cannot install disk images, so Macs without the agent do not get it."
            : "Macs managed only by MDM do not install it: MDM needs a package signed with a Developer ID Installer certificate that puts an app in /Applications."}
      </p>
    </>
  );
}

function signingNote(v: AppVersion | null | undefined) {
  const s = v?.signing;
  if (!s) return null;
  const expires = s.expires_at ? new Date(s.expires_at) : null;
  const days = expires ? Math.floor((expires.getTime() - Date.now()) / 86_400_000) : null;
  if (days !== null && days < 0) return <Badge tone="bad">Profile expired</Badge>;
  if (days !== null && days < 30) return <Badge tone="warn">Profile expires in {plural(days, "day")}</Badge>;
  return null;
}

export function AppsPage() {
  useTitle("Apps");
  const apps = useQuery({ queryKey: ["apps"], queryFn: api.apps });
  const items = apps.data?.items ?? [];
  return (
    <>
      <PageHeader title="Apps" lead="Upload your own iPhone, iPad, Android and Mac apps, put them on devices with a policy, and Forest keeps every device on the newest version." actions={<UploadButton />} />
      {apps.isPending ? (
        <Loading label="Loading apps" />
      ) : apps.isError ? (
        <ErrorNote error={apps.error} retry={() => void apps.refetch()} />
      ) : items.length === 0 ? (
        <EmptyState icon="box" title="No apps in the library yet" actions={<UploadButton label="Upload the first app" />}>
          <p>
            Upload an <strong>.ipa</strong> exported from Xcode with <strong>Enterprise (in-house)</strong> or <strong>Ad Hoc</strong> distribution. Apple does not let MDM install App Store or TestFlight builds from a file, so Forest refuses those and says why.
          </p>
          <p>
            Or upload a signed Android <strong>.apk</strong>. It installs on Android devices enrolled with the Forest agent, and on fully managed Android Enterprise devices once the <Link to="/setup/android">companion app</Link> is set up. Both install every new version silently.
          </p>
          <p>
            For Macs, upload a <strong>.pkg</strong> or a <strong>.dmg</strong> that holds one app or one package. The <Link to="/setup/agent">Forest agent</Link> installs both on Macs it runs on. Macs managed only by MDM install a package when it is signed with a Developer ID Installer certificate and puts an app in /Applications.
          </p>
          <p>Then add the app to a policy under Apps, or as the kiosk app for single-app mode.</p>
        </EmptyState>
      ) : (
        <Card flush>
          <div className="tablewrap">
            <table className="table">
              <caption className="sr-only">Apps in the library</caption>
              <thead>
                <tr>
                  <th scope="col">App</th>
                  <th scope="col">Newest version</th>
                  <th scope="col" className="col-md">
                    Runs on
                  </th>
                  <th scope="col" className="col-md">
                    Uploaded
                  </th>
                </tr>
              </thead>
              <tbody>
                {items.map((a: AppItem) => (
                  <tr key={a.id}>
                    <td>
                      <Link to={`/apps/${a.id}`}>{a.name}</Link>
                      <div className="muted mono">{a.identifier}</div>
                    </td>
                    <td>
                      {a.latest?.label ?? "None"} {signingNote(a.latest)}
                    </td>
                    <td className="col-md">{platformList(arr(a.platforms) as Platform[])}</td>
                    <td className="col-md">{relativeTime(a.latest?.created_at ?? a.updated_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </Card>
      )}
    </>
  );
}

function Installs({ app }: { app: App }) {
  const installs = useQuery({ queryKey: ["apps", "installs", app.id], queryFn: () => api.appInstalls(app.id), refetchInterval: 15_000 });
  const index = useDeviceIndex();
  const label = new Map(arr(app.versions).map((v) => [v.id, v.label]));
  if (installs.isPending) return <Loading label="Loading devices" />;
  if (installs.isError) return <ErrorNote error={installs.error} retry={() => void installs.refetch()} />;
  const rows = installs.data.items;
  if (rows.length === 0) {
    return (
      <Note tone="info">
        <p>
          No device has been given this app yet. Add it to a <Link to="/policies">policy</Link> under Apps (or as a kiosk app) that is assigned to iPhones or iPads.
        </p>
      </Note>
    );
  }
  return (
    <div className="tablewrap">
      <table className="table">
        <caption className="sr-only">Devices given {app.name}</caption>
        <thead>
          <tr>
            <th scope="col">Device</th>
            <th scope="col">Status</th>
            <th scope="col">Version</th>
            <th scope="col" className="col-md">
              Updated
            </th>
          </tr>
        </thead>
        <tbody>
          {rows.map((r: AppInstall) => {
            const st = INSTALL_STATUS[r.status] ?? { label: r.status, tone: "muted" as const };
            return (
              <tr key={r.device_id}>
                <td>{index.loaded ? <DeviceRef id={r.device_id} index={index.map} /> : r.device_name}</td>
                <td>
                  <Badge tone={st.tone}>{st.label}</Badge>
                  {r.detail ? <p className="muted">{r.detail}</p> : null}
                </td>
                <td>{label.get(r.version_id) ?? "A deleted version"}</td>
                <td className="col-md">{relativeTime(r.updated_at)}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

export function AppPage() {
  const { appId = "" } = useParams();
  const can = useCan();
  const qc = useQueryClient();
  const toast = useToast();
  const navigate = useNavigate();
  const q = useQuery({ queryKey: ["apps", "one", appId], queryFn: () => api.app(appId), retry: (n, e) => !(e instanceof ApiError && e.status === 404) && n < 2 });
  useTitle(q.data?.name ?? "App");
  const [renaming, setRenaming] = useState(false);
  const [newName, setNewName] = useState("");
  const [deleting, setDeleting] = useState(false);
  const [dropping, setDropping] = useState<AppVersion | null>(null);

  if (q.isError && q.error instanceof ApiError && q.error.status === 404) return <NotFound />;
  if (q.isPending) return <Loading label="Loading app" />;
  if (q.isError) return <ErrorNote error={q.error} retry={() => void q.refetch()} />;
  const app = q.data;
  const versions = arr(app.versions);
  const latest = versions[0];
  const refresh = () => qc.invalidateQueries({ queryKey: ["apps"] });

  return (
    <>
      <PageHeader
        back={{ to: "/apps", label: "Apps" }}
        title={app.name}
        lead={<span className="mono">{app.identifier}</span>}
        actions={
          <span className="row">
            <UploadButton label="Upload a new version" variant="secondary" />
            <Button
              icon="edit"
              blocked={can("admin")}
              onClick={() => {
                setNewName(app.name);
                setRenaming(true);
              }}
            >
              Rename
            </Button>
            <Button icon="trash" blocked={can("admin")} onClick={() => setDeleting(true)}>
              Delete
            </Button>
          </span>
        }
      />
      <div className="stack">
        <Card title="Newest version">
          {app.kind === "apk" ? (
            <>
              <Facts
                rows={[
                  ["Version", latest?.label ?? "None"],
                  ["Package", app.identifier],
                  ["Needs at least", latest?.min_os ? `Android API level ${latest.min_os}` : "Not stated"],
                  ["Signed with", latest?.signing ? (DISTRIBUTION[latest.signing.distribution] ?? latest.signing.distribution) : "Unknown"],
                  ["Signed by", latest?.signing?.team || "Unknown"],
                  ["Certificate SHA-256", latest?.signing?.cert_sha256 ? <code className="mono">{latest.signing.cert_sha256}</code> : "Unknown"],
                ]}
              />
              <p className="muted">Android installs an update only when it is signed with the same certificate, so Forest refuses uploads signed with another one. Installs on Android devices enrolled with the Forest agent, and on fully managed Android Enterprise devices through the <Link to="/setup/android">companion app</Link>.</p>
            </>
          ) : app.kind === "pkg" || app.kind === "dmg" ? (
            <MacFacts app={app} latest={latest} />
          ) : (
            <>
              <Facts
                rows={[
                  ["Version", <>{latest?.label ?? "None"} {signingNote(latest)}</>],
                  ["Runs on", platformList(arr(app.platforms) as Platform[])],
                  ["Needs at least", latest?.min_os ? `iOS ${latest.min_os}` : "Not stated"],
                  ["Signed for", latest?.signing ? (DISTRIBUTION[latest.signing.distribution] ?? latest.signing.distribution) : "Unknown"],
                  ["Signed by", latest?.signing?.team ? `${latest.signing.team}${latest.signing.team_id ? ` (${latest.signing.team_id})` : ""}` : "Unknown"],
                  ["Profile expires", latest?.signing?.expires_at ? formatDate(latest.signing.expires_at) : "Unknown"],
                  ["Devices in profile", latest?.signing?.devices?.length ? plural(latest.signing.devices.length, "device") : "Any device"],
                ]}
              />
              <p className="muted">After the profile expires the app stops opening on devices. Upload a build signed with a renewed profile before then; Forest moves devices to it.</p>
            </>
          )}
        </Card>
        <Card title="Devices" flush>
          <Installs app={app} />
        </Card>
        <Card title={`Versions (${versions.length})`} flush>
          <div className="tablewrap">
            <table className="table">
              <caption className="sr-only">Versions of {app.name}</caption>
              <thead>
                <tr>
                  <th scope="col">Version</th>
                  <th scope="col" className="col-md">
                    File
                  </th>
                  <th scope="col">Uploaded</th>
                  <th scope="col">
                    <span className="sr-only">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {versions.map((v, i) => (
                  <tr key={v.id}>
                    <td>
                      {v.label} {i === 0 ? <Badge tone="ok">Newest</Badge> : null} {signingNote(v)}
                    </td>
                    <td className="col-md">
                      {v.file_name}, {formatBytes(v.size)}
                      <div className="muted mono" title="SHA-256">
                        {v.sha256.slice(0, 16)}…
                      </div>
                    </td>
                    <td>{relativeTime(v.created_at)}</td>
                    <td>
                      {versions.length > 1 ? (
                        <Button size="sm" variant="ghost" icon="trash" blocked={can("admin")} onClick={() => setDropping(v)}>
                          Delete<span className="sr-only"> version {v.label}</span>
                        </Button>
                      ) : null}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </Card>
      </div>

      <Dialog
        open={renaming}
        onClose={() => setRenaming(false)}
        title={`Rename ${app.name}`}
        size="sm"
        onSubmit={(e) => {
          e.preventDefault();
          void api
            .renameApp(app.id, newName)
            .then(() => refresh())
            .then(() => {
              toast.ok("Renamed");
              setRenaming(false);
            })
            .catch((err: unknown) => toast.error(messageOf(err)));
        }}
        footer={
          <>
            <Button onClick={() => setRenaming(false)}>Cancel</Button>
            <Button type="submit" variant="primary">
              Save
            </Button>
          </>
        }
      >
        <TextField label="Name" value={newName} onChange={(e) => setNewName(e.target.value)} required autoFocus help="Shown in Forest only. A new upload sets it back to the name inside the app." />
      </Dialog>
      <ConfirmDialog
        open={deleting}
        onClose={() => setDeleting(false)}
        title={`Delete ${app.name} and all its versions?`}
        confirmLabel="Delete app"
        danger
        onConfirm={async () => {
          await api.deleteApp(app.id);
          await refresh();
          toast.ok(`${app.name} deleted`);
          navigate("/apps");
        }}
      >
        <p>Take the app out of every policy first; Forest refuses while a policy still lists it. Devices keep the app installed until they leave management.</p>
      </ConfirmDialog>
      <ConfirmDialog
        open={dropping !== null}
        onClose={() => setDropping(null)}
        title={`Delete version ${dropping?.label ?? ""}?`}
        confirmLabel="Delete version"
        danger
        onConfirm={async () => {
          if (!dropping) return;
          await api.deleteAppVersion(app.id, dropping.id);
          await refresh();
          toast.ok(`Version ${dropping.label} deleted`);
        }}
      >
        <p>
          {dropping?.id === latest?.id
            ? "This is the newest version. Devices that follow the newest are sent the previous version instead, and iOS may refuse to go back to an older one."
            : "Devices already on it keep it. Forest refuses while a policy pins this version."}
        </p>
      </ConfirmDialog>
    </>
  );
}
