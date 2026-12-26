// Settings: the organization, the people who can sign in, API tokens, how to
// connect an AI assistant, your own account, and what is running.
import { useEffect, useState } from "react";
import type { FormEvent } from "react";
import { Link, Navigate, useNavigate, useParams } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { SecurityPanel } from "../Security";
import { fieldsOf } from "../api/client";
import { api } from "../api/endpoints";
import type { ApiToken, NewApiToken, User } from "../api/types";
import { arr } from "../api/types";
import { ROLE_HELP, ROLE_LABEL } from "../lib/labels";
import { formatDate, relativeTime } from "../lib/format";
import { platformList } from "../lib/platform";
import { roleAllows, useCan, useMe, useRole, useTheme, useTitle } from "../session";
import type { ThemeChoice } from "../session";
import { ConfirmDialog, Dialog } from "../ui/Dialog";
import { Menu } from "../ui/Menu";
import { TabPanel, Tabs } from "../ui/Tabs";
import { useToast } from "../ui/Toast";
import { Badge, Button, Card, CopyField, EmptyState, ErrorNote, Facts, Loading, Note, PageHeader } from "../ui/core";
import { Segmented, SelectField, TextField } from "../ui/form";
import { NotFound } from "./NotFound";

const ROLES = (["viewer", "operator", "admin"] as const).map((r) => ({ value: r, label: `${ROLE_LABEL[r]}: ${ROLE_HELP[r]}` }));

// ---- general ----

function General() {
  const can = useCan();
  const qc = useQueryClient();
  const toast = useToast();
  const settings = useQuery({ queryKey: ["settings"], queryFn: api.settings });
  const [org, setOrg] = useState("");
  const [url, setUrl] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);

  useEffect(() => {
    if (settings.data) {
      setOrg(settings.data.org_name);
      setUrl(settings.data.public_url);
    }
  }, [settings.data]);

  if (settings.isPending) return <Loading label="Loading settings" />;
  if (settings.isError) return <ErrorNote error={settings.error} retry={() => void settings.refetch()} />;
  const locked = settings.data.public_url_locked;
  const fe = fieldsOf(error);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      const body: { org_name?: string; public_url?: string } = {};
      if (org.trim() !== settings.data.org_name) body.org_name = org.trim();
      if (!locked && url.trim() !== settings.data.public_url) body.public_url = url.trim();
      await api.updateSettings(body);
      await qc.invalidateQueries();
      toast.ok("Settings saved");
    } catch (err) {
      setError(err);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Card title="Organization and address">
      <form className="stack narrow" onSubmit={(e) => void submit(e)} noValidate>
        <TextField label="Organization name" value={org} onChange={(e) => setOrg(e.target.value)} error={fe.org_name} help="Shown to people on the enrollment page and on managed devices." />
        <TextField
          label="Server address"
          type="url"
          value={url}
          onChange={(e) => setUrl(e.target.value)}
          error={fe.public_url}
          readOnly={locked}
          placeholder="https://forest.example.test"
          help={
            locked
              ? "Set by FOREST_PUBLIC_URL in your deployment. Change it there."
              : "The address devices use to reach this server. It has to be https and reachable from wherever your devices are. Enrollment links are built from it."
          }
        />
        {!locked && settings.data.public_url && url.trim() !== settings.data.public_url ? (
          <Note tone="warning">
            <p>Devices that already enrolled keep using the old address. Change this only if the old address keeps working, or you are ready to enroll them again.</p>
          </Note>
        ) : null}
        {error && Object.keys(fe).length === 0 ? <ErrorNote error={error} /> : null}
        <div className="formactions">
          <Button type="submit" variant="primary" busy={busy} blocked={can("admin")}>
            Save
          </Button>
        </div>
      </form>
    </Card>
  );
}

// ---- people ----

function UserDialog({ open, onClose, user }: { open: boolean; onClose: () => void; user?: User }) {
  const qc = useQueryClient();
  const toast = useToast();
  const me = useMe();
  const [email, setEmail] = useState("");
  const [name, setName] = useState("");
  const [role, setRole] = useState("operator");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const self = user && me.data?.id === user.id;

  useEffect(() => {
    if (open) {
      setEmail(user?.email ?? "");
      setName(user?.name ?? "");
      setRole(user?.role ?? "operator");
      setPassword("");
      setError(null);
    }
  }, [open, user]);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      if (user) {
        await api.updateUser(user.id, { name: name.trim(), ...(self ? {} : { role }), ...(password ? { password } : {}) });
        toast.ok(password ? `Saved. ${user.name || user.email} has been signed out and needs the new password.` : "Saved");
      } else {
        await api.createUser({ email: email.trim(), name: name.trim(), role, password });
        toast.ok(`Added ${email.trim()}`);
      }
      await qc.invalidateQueries({ queryKey: ["users"] });
      onClose();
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
      onClose={onClose}
      title={user ? `Edit ${user.name || user.email}` : "Add a console account"}
      onSubmit={(e) => void submit(e)}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            {user ? "Save" : "Add account"}
          </Button>
        </>
      }
    >
      {user ? null : <TextField label="Email" type="email" autoComplete="off" value={email} onChange={(e) => setEmail(e.target.value)} error={fe.email} required autoFocus placeholder="sam@example.test" />}
      <TextField label="Name" optional value={name} onChange={(e) => setName(e.target.value)} error={fe.name} />
      {self ? (
        <p className="muted">You cannot change your own role. Ask another administrator.</p>
      ) : (
        <SelectField label="Role" value={role} onChange={(e) => setRole(e.target.value)} options={ROLES} error={fe.role} />
      )}
      {self ? null : (
        <TextField
          label={user ? "New password" : "Password"}
          optional={Boolean(user)}
          type="password"
          autoComplete="new-password"
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          error={fe.password}
          help={user ? "Leave empty to keep their password. Setting one signs them out everywhere." : "Forest does not send email. Pass the password on yourself; they can change it after signing in."}
        />
      )}
      {error && Object.keys(fe).length === 0 ? <ErrorNote error={error} /> : null}
    </Dialog>
  );
}

function ConsoleAccess() {
  const role = useRole();
  const isAdmin = roleAllows(role, "admin");
  const me = useMe();
  const qc = useQueryClient();
  const toast = useToast();
  const users = useQuery({ queryKey: ["users"], queryFn: api.users, enabled: isAdmin });
  const [editing, setEditing] = useState<User | "new" | null>(null);
  const [deleting, setDeleting] = useState<User | null>(null);

  if (!isAdmin) {
    return (
      <Note tone="info">
        <p>Only administrators can see and change who has access to Forest.</p>
      </Note>
    );
  }
  if (users.isPending) return <Loading label="Loading console accounts" />;
  if (users.isError) return <ErrorNote error={users.error} retry={() => void users.refetch()} />;

  const setDisabled = async (u: User, disabled: boolean) => {
    try {
      await api.updateUser(u.id, { disabled });
      await qc.invalidateQueries({ queryKey: ["users"] });
      toast.ok(disabled ? `${u.name || u.email} can no longer sign in` : `${u.name || u.email} can sign in again`);
    } catch (e) {
      toast.error(e);
    }
  };

  return (
    <>
      <p className="muted">
        Accounts that sign in to this console. Someone who only uses a managed device does not need one: add them under <Link to="/people">People</Link> and assign their devices there.
      </p>
      <Card
        title="Console accounts"
        flush
        actions={
          <Button size="sm" variant="primary" icon="plus" onClick={() => setEditing("new")}>
            Add an account
          </Button>
        }
      >
        <div className="tablewrap">
          <table className="table">
            <caption className="sr-only">People who can sign in</caption>
            <thead>
              <tr>
                <th scope="col">Person</th>
                <th scope="col">Role</th>
                <th scope="col" className="col-md">
                  Last signed in
                </th>
                <th scope="col">
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {users.data.items.map((u) => {
                const self = me.data?.id === u.id;
                return (
                  <tr key={u.id}>
                    <td>
                      <span className="table__main">{u.name || u.email}</span>
                      {self ? " (you)" : ""}
                      <div className="table__sub">{u.email}</div>
                    </td>
                    <td>
                      {ROLE_LABEL[u.role] ?? u.role} {u.disabled ? <Badge tone="warn">Sign-in turned off</Badge> : null}
                    </td>
                    <td className="col-md">{u.last_login_at ? relativeTime(u.last_login_at) : <span className="muted">Never</span>}</td>
                    <td className="table__actions">
                      <Menu
                        label={`Actions for ${u.name || u.email}`}
                        icon="more"
                        iconOnly
                        variant="ghost"
                        items={[
                          { id: "edit", label: "Edit", icon: "edit", onSelect: () => setEditing(u) },
                          { id: "disable", label: u.disabled ? "Allow sign-in again" : "Turn off sign-in", icon: "lock", blocked: self ? "You cannot turn off your own sign-in" : null, onSelect: () => void setDisabled(u, !u.disabled) },
                          { id: "delete", label: "Remove", icon: "trash", danger: true, blocked: self ? "You cannot remove yourself" : null, onSelect: () => setDeleting(u) },
                        ]}
                      />
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </Card>
      <Card title="What each role can do">
        <Facts rows={(["viewer", "operator", "admin"] as const).map((r) => [ROLE_LABEL[r], ROLE_HELP[r]])} />
        <p className="muted">Commands that run code or cannot be undone (typed scripts, native commands, app installs, wipe, unenroll) need the admin role. Operators can run scripts an administrator saved.</p>
      </Card>
      <UserDialog open={editing !== null} onClose={() => setEditing(null)} user={editing && editing !== "new" ? editing : undefined} />
      <ConfirmDialog
        open={deleting !== null}
        onClose={() => setDeleting(null)}
        title={`Remove ${deleting?.name || deleting?.email || ""}?`}
        confirmLabel="Remove account"
        danger
        onConfirm={async () => {
          if (!deleting) return;
          await api.deleteUser(deleting.id);
          await qc.invalidateQueries({ queryKey: ["users"] });
          toast.ok("Removed");
        }}
      >
        <p>They are signed out and can no longer sign in. What they did stays in the audit log.</p>
      </ConfirmDialog>
    </>
  );
}

// ---- API tokens ----

function TokenDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const qc = useQueryClient();
  const [name, setName] = useState("");
  const [role, setRole] = useState("viewer");
  const [days, setDays] = useState("90");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [scopes, setScopes] = useState("");
  const [made, setMade] = useState<NewApiToken | null>(null);

  useEffect(() => {
    if (open) {
      setName("");
      setRole("viewer");
      setDays("90");
      setError(null);
      setScopes("");
      setMade(null);
    }
  }, [open]);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (made) return;
    setBusy(true);
    setError(null);
    try {
      const n = Number.parseInt(days, 10);
      setMade(await api.createApiToken({ scopes: scopes.split(/[ ,]+/).filter(Boolean), name: name.trim(), role, expires_in_days: n > 0 ? n : undefined }));
      await qc.invalidateQueries({ queryKey: ["api-tokens"] });
    } catch (err) {
      setError(err);
    } finally {
      setBusy(false);
    }
  };
  const fe = fieldsOf(error);

  if (made) {
    return (
      <Dialog open={open} onClose={onClose} title="Copy the token now" footer={<Button variant="primary" onClick={onClose}>I have copied it</Button>}>
        <CopyField label={`Token for ${name.trim()}`} value={made.token} />
        <Note tone="warning">
          <p>This is the only time Forest shows the token. Store it in a password manager or your tool's secret settings. If it is lost, revoke it and make a new one.</p>
        </Note>
      </Dialog>
    );
  }
  return (
    <Dialog
      open={open}
      onClose={onClose}
      title="New API token"
      onSubmit={(e) => void submit(e)}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            Create token
          </Button>
        </>
      }
    >
      <TextField label="Name" value={name} onChange={(e) => setName(e.target.value)} error={fe.name} required autoFocus placeholder="Inventory export" help="What will use this token." />
      <SelectField label="Role" value={role} onChange={(e) => setRole(e.target.value)} options={ROLES} error={fe.role} help="Give it the least it needs. A viewer token can read but not change anything." />
      <TextField label="Write scopes" optional value={scopes} onChange={e=>setScopes(e.target.value)} help="Comma-separated operation IDs, e.g. devices.command, policies.create. Leave blank for read-only access." />
      <TextField label="Stops working after (days)" optional type="number" inputMode="numeric" min={0} value={days} onChange={(e) => setDays(e.target.value)} error={fe.expires_in_days} help="Empty means it never expires." />
      {error && Object.keys(fe).length === 0 ? <ErrorNote error={error} /> : null}
    </Dialog>
  );
}

function Tokens() {
  const role = useRole();
  const isAdmin = roleAllows(role, "admin");
  const qc = useQueryClient();
  const toast = useToast();
  const tokens = useQuery({ queryKey: ["api-tokens"], queryFn: api.apiTokens, enabled: isAdmin });
  const [creating, setCreating] = useState(false);
  const [revoking, setRevoking] = useState<ApiToken | null>(null);

  if (!isAdmin) {
    return (
      <Note tone="info">
        <p>Only administrators can create and revoke API tokens.</p>
      </Note>
    );
  }
  if (tokens.isPending) return <Loading label="Loading tokens" />;
  if (tokens.isError) return <ErrorNote error={tokens.error} retry={() => void tokens.refetch()} />;
  const items = tokens.data.items;

  return (
    <>
      {items.length === 0 ? (
        <EmptyState
          icon="key"
          title="No API tokens"
          actions={
            <Button variant="primary" onClick={() => setCreating(true)}>
              Create a token
            </Button>
          }
        >
          <p>A token lets a script, an integration or an AI assistant use Forest without a person's password. Each token has a role, like a person does.</p>
        </EmptyState>
      ) : (
        <Card
          title="API tokens"
          flush
          actions={
            <Button size="sm" variant="primary" icon="plus" onClick={() => setCreating(true)}>
              New token
            </Button>
          }
        >
          <div className="tablewrap">
            <table className="table">
              <caption className="sr-only">API tokens</caption>
              <thead>
                <tr>
                  <th scope="col">Name</th>
                  <th scope="col">Role</th>
                  <th scope="col" className="col-md">
                    Last used
                  </th>
                  <th scope="col" className="col-md">
                    Expires
                  </th>
                  <th scope="col">
                    <span className="sr-only">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {items.map((t) => {
                  const expired = t.expires_at ? new Date(t.expires_at).getTime() < Date.now() : false;
                  return (
                    <tr key={t.id}>
                      <td>
                        <span className="table__main">{t.name}</span>
                        <div className="table__sub">
                          Starts with <code>{t.prefix}</code> · {t.scopes?.join(", ") || "Read only"}
                          {t.created_by ? `, created by ${t.created_by}` : ""}
                        </div>
                      </td>
                      <td>{ROLE_LABEL[t.role] ?? t.role}</td>
                      <td className="col-md">{t.last_used_at ? relativeTime(t.last_used_at) : <span className="muted">Never</span>}</td>
                      <td className="col-md">{expired ? <Badge tone="muted">Expired</Badge> : t.expires_at ? formatDate(t.expires_at) : "Never"}</td>
                      <td className="table__actions">
                        <Button size="sm" onClick={() => setRevoking(t)}>
                          Revoke
                        </Button>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </Card>
      )}
      <TokenDialog open={creating} onClose={() => setCreating(false)} />
      <ConfirmDialog
        open={revoking !== null}
        onClose={() => setRevoking(null)}
        title={`Revoke the token ${revoking?.name ?? ""}?`}
        confirmLabel="Revoke token"
        danger
        onConfirm={async () => {
          if (!revoking) return;
          await api.deleteApiToken(revoking.id);
          await qc.invalidateQueries({ queryKey: ["api-tokens"] });
          toast.ok("Token revoked");
        }}
      >
        <p>Whatever uses it stops working straight away. This cannot be undone; make a new token if you need one.</p>
      </ConfirmDialog>
    </>
  );
}

// ---- AI assistant ----

function Assistant() {
  const server = useQuery({ queryKey: ["server"], queryFn: api.server });
  if (server.isPending) return <Loading />;
  if (server.isError) return <ErrorNote error={server.error} retry={() => void server.refetch()} />;
  // Before the server address is set the API reports paths only; this page's own origin is then the address in use.
  const abs = (u: string) => (/^https?:\/\//.test(u) ? u : window.location.origin + u);
  const mcp = abs(server.data.mcp_url);
  const openapi = abs(server.data.openapi_url);
  const token = "fst_PASTE_YOUR_TOKEN";
  const json = JSON.stringify({ mcpServers: { forest: { type: "http", url: mcp, headers: { Authorization: `Bearer ${token}` } } } }, null, 2);
  return (
    <div className="stack stack--lg">
      <Card title="Connect an AI assistant">
        <p>
          Forest speaks the Model Context Protocol (MCP). An assistant connected to it can do what the console does: look up devices, explain why one is not compliant, send commands, change policies. Every operation in the console is
          available as a tool, with the same roles and the same audit log.
        </p>
        <ol className="steps">
          <li>
            <p>
              <strong>Create an API token</strong> under <Link to="/settings/tokens">API tokens</Link>. Its role is the most the assistant can do. Start with Viewer and raise it when you trust the setup.
            </p>
          </li>
          <li>
            <p>
              <strong>Give your assistant this address</strong> and the token as a bearer token.
            </p>
            <CopyField label="MCP address" value={mcp} />
          </li>
          <li>
            <p>
              <strong>Ask it something</strong>, for example “which devices have not checked in this week?”
            </p>
          </li>
        </ol>
      </Card>
      <Card title="Ready-made configuration">
        <p className="muted">
          Replace <code>{token}</code> with your token.
        </p>
        <CopyField label="Claude Code" value={`claude mcp add --transport http forest ${mcp} --header "Authorization: Bearer ${token}"`} multiline />
        <CopyField label="Clients that read an mcpServers JSON file" value={json} multiline />
        <CopyField label="Anything else: a streamable HTTP MCP server with this header" value={`Authorization: Bearer ${token}`} />
      </Card>
      <Card title="REST API">
        <p>The same operations are a plain REST API, described by an OpenAPI document you can load into any API client or code generator.</p>
        <CopyField label="OpenAPI document" value={openapi} />
        <CopyField label="Try it" value={`curl -H "Authorization: Bearer ${token}" ${abs("/api/v1/devices")}`} multiline />
      </Card>
    </div>
  );
}

// ---- your account ----

function Account() {
  const me = useMe();
  const toast = useToast();
  const [theme, setTheme] = useTheme();
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [again, setAgain] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [mismatch, setMismatch] = useState(false);
  const [done, setDone] = useState(false);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setDone(false);
    if (next !== again) {
      setMismatch(true);
      return;
    }
    setMismatch(false);
    setBusy(true);
    setError(null);
    try {
      await api.changePassword({ current, new: next });
      setCurrent("");
      setNext("");
      setAgain("");
      setDone(true);
      toast.ok("Password changed");
      window.location.reload();
    } catch (err) {
      setError(err);
    } finally {
      setBusy(false);
    }
  };
  const fe = fieldsOf(error);

  return (
    <div className="stack stack--lg">
      <Card title="You">
        <Facts
          rows={[
            ["Name", me.data?.name],
            ["Role", me.data ? `${ROLE_LABEL[me.data.role] ?? me.data.role}. ${ROLE_HELP[me.data.role] ?? ""}` : null],
          ]}
        />
      </Card>
      <SecurityPanel />
      <Card title="Change your password">
        <form className="stack narrow" onSubmit={(e) => void submit(e)} noValidate>
          <TextField label="Current password" type="password" autoComplete="current-password" value={current} onChange={(e) => setCurrent(e.target.value)} error={fe.current} required />
          <TextField label="New password" type="password" autoComplete="new-password" value={next} onChange={(e) => setNext(e.target.value)} error={fe.new} required />
          <TextField label="New password again" type="password" autoComplete="new-password" value={again} onChange={(e) => setAgain(e.target.value)} error={mismatch ? "The two new passwords are not the same." : undefined} required />
          {error && Object.keys(fe).length === 0 ? <ErrorNote error={error} /> : null}
          {done ? (
            <Note tone="success" title="Password changed">
              <p>You have been signed out everywhere else. This browser stays signed in.</p>
            </Note>
          ) : (
            <p className="muted">Changing it signs you out everywhere else.</p>
          )}
          <div className="formactions">
            <Button type="submit" variant="primary" busy={busy}>
              Change password
            </Button>
          </div>
        </form>
      </Card>
      <Card title="Appearance">
        <Segmented<ThemeChoice>
          legend="Theme"
          value={theme}
          onChange={setTheme}
          options={[
            { value: "system", label: "Match my device" },
            { value: "light", label: "Light" },
            { value: "dark", label: "Dark" },
          ]}
        />
      </Card>
    </div>
  );
}

// ---- about ----

function About() {
  const server = useQuery({ queryKey: ["server"], queryFn: api.server });
  const channels = useQuery({ queryKey: ["channels"], queryFn: api.channels });
  if (server.isPending) return <Loading />;
  if (server.isError) return <ErrorNote error={server.error} retry={() => void server.refetch()} />;
  const s = server.data;
  return (
    <div className="stack stack--lg">
      <Card title="This server">
        <Facts
          rows={[
            ["Forest version", s.version],
            ["Database", s.database === "sqlite" ? "SQLite (a file on this server)" : s.database === "postgres" ? "PostgreSQL" : s.database],
            ["Server address", s.public_url || <span className="muted">Not set yet</span>],
          ]}
        />
        <p className="muted">Forest runs entirely on this server. The console loads nothing from other sites.</p>
      </Card>
      <Card title="Ways to manage devices">
        <ul className="chandesc">
          {(channels.data?.items ?? []).map((c) => (
            <li key={c.id}>
              <p className="chandesc__name">
                <Link to={`/setup/${c.id}`}>{c.name}</Link> <span className="muted">for {platformList(arr(c.platforms))}</span>
              </p>
              <p>{c.description}</p>
            </li>
          ))}
        </ul>
      </Card>
    </div>
  );
}

const TABS = [
  { id: "general", label: "General" },
  { id: "access", label: "Console access" },
  { id: "tokens", label: "API tokens" },
  { id: "assistant", label: "AI assistant" },
  { id: "account", label: "Your account" },
  { id: "about", label: "About" },
];

export function SettingsPage() {
  const { tab = "general" } = useParams();
  const navigate = useNavigate();
  useTitle("Settings");
  // Console accounts used to live under /settings/people; that name now means device owners.
  if (tab === "people") return <Navigate to="/settings/access" replace />;
  if (!TABS.some((t) => t.id === tab)) return <NotFound />;
  return (
    <>
      <PageHeader title="Settings" />
      <Tabs label="Settings sections" idBase="settings" value={tab} onChange={(t) => void navigate(`/settings/${t}`, { replace: true })} tabs={TABS} />
      <TabPanel id={tab} idBase="settings">
        {tab === "general" ? <General /> : null}
        {tab === "access" ? <ConsoleAccess /> : null}
        {tab === "tokens" ? <Tokens /> : null}
        {tab === "assistant" ? <Assistant /> : null}
        {tab === "account" ? <Account /> : null}
        {tab === "about" ? <About /> : null}
      </TabPanel>
    </>
  );
}
