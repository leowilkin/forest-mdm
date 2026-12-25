import { useState } from "react";
import type { FormEvent, ReactNode } from "react";
import { Navigate, useNavigate, useSearchParams } from "react-router-dom";
import { useQueryClient } from "@tanstack/react-query";
import { fieldsOf, messageOf } from "../api/client";
import { api } from "../api/endpoints";
import { useMe, useSetupStatus, useTheme, useTitle } from "../session";
import { Logo, Rings } from "../ui/Icon";
import { Button, IconButton, Loading, Note } from "../ui/core";
import { TextField } from "../ui/form";

function AuthFrame({ title, lead, children, aside }: { title: string; lead: ReactNode; children: ReactNode; aside?: ReactNode }) {
  const [theme, setTheme] = useTheme();
  const next = theme === "system" ? "light" : theme === "light" ? "dark" : "system";
  return (
    <div className="auth">
      <div className="auth__panel">
        <header className="auth__top">
          <span className="auth__brand">
            <Logo size={32} />
            <span>Forest</span>
          </span>
          <IconButton icon={theme === "system" ? "auto" : theme === "light" ? "sun" : "moon"} label={`Theme: ${theme}. Switch theme`} onClick={() => setTheme(next)} />
        </header>
        <main className="auth__main">
          <h1 className="auth__title">{title}</h1>
          <div className="auth__lead">{lead}</div>
          {children}
        </main>
      </div>
      {aside ? <aside className="auth__aside">{aside}</aside> : null}
    </div>
  );
}

/** Only ever follow a path on this site after signing in. */
function safeNext(next: string | null): string {
  return next && next.startsWith("/") && !next.startsWith("//") ? next : "/";
}

export function SignIn() {
  useTitle("Sign in");
  const status = useSetupStatus();
  const me = useMe();
  const qc = useQueryClient();
  const navigate = useNavigate();
  const [params] = useSearchParams();
  const next = safeNext(params.get("next"));
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  if (status.data && !status.data.initialized) return <Navigate to="/welcome" replace />;
  if (me.data) return <Navigate to={next} replace />;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      await api.login({ email: email.trim(), password });
      await qc.invalidateQueries({ queryKey: ["me"] });
      navigate(next, { replace: true });
    } catch (err) {
      // Includes "too many attempts": the server's message says how long to wait.
      setError(messageOf(err));
      setBusy(false);
    }
  };

  return (
    <AuthFrame
      title="Sign in"
      lead={<p>{status.data?.org_name && status.data.org_name !== "Forest" ? `${status.data.org_name} manages its devices with Forest.` : "Manage your devices with Forest."}</p>}
    >
      {params.get("next") ? (
        <Note tone="info">
          <p>Sign in to continue where you were.</p>
        </Note>
      ) : null}
      <form className="auth__form" onSubmit={submit} noValidate>
        <TextField label="Email" type="email" name="email" autoComplete="username" autoCapitalize="off" spellCheck={false} required value={email} onChange={(e) => setEmail(e.target.value)} autoFocus />
        <TextField label="Password" type="password" name="password" autoComplete="current-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
        {error ? <Note tone="danger">{error}</Note> : null}
        <Button type="submit" variant="primary" size="lg" busy={busy}>
          Sign in
        </Button>
      </form>
      <p className="auth__hint">Forgot your password? Another administrator can set a new one under Settings, Users.</p>
    </AuthFrame>
  );
}

export function Welcome() {
  useTitle("Welcome");
  const status = useSetupStatus();
  const qc = useQueryClient();
  const navigate = useNavigate();
  const [v, setV] = useState({ setup_code: "", name: "", email: "", password: "" });
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [formError, setFormError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  if (status.isPending) {
    return (
      <div className="splash">
        <Logo size={44} />
        <Loading label="Starting" />
      </div>
    );
  }
  if (status.data?.initialized && !busy) return <Navigate to="/" replace />;

  const set = (k: keyof typeof v) => (e: { target: { value: string } }) => {
    setV((cur) => ({ ...cur, [k]: e.target.value }));
    if (errors[k]) setErrors((cur) => ({ ...cur, [k]: "" }));
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (busy) return;
    const local: Record<string, string> = {};
    if (!v.setup_code.trim()) local.setup_code = "Enter the setup code from the server log.";
    if (!v.email.trim()) local.email = "Enter the email you will sign in with.";
    if (v.password.length < 10) local.password = "Use at least 10 characters.";
    setErrors(local);
    setFormError(null);
    if (Object.keys(local).length) return;
    setBusy(true);
    try {
      // The server ignores dashes and capitals; spaces from a careless paste are dropped here.
      await api.createAdmin({ setup_code: v.setup_code.replace(/\s+/g, ""), email: v.email.trim(), name: v.name.trim() || undefined, password: v.password });
      await Promise.all([qc.invalidateQueries({ queryKey: ["setup-status"] }), qc.invalidateQueries({ queryKey: ["me"] })]);
      navigate("/setup", { replace: true });
    } catch (err) {
      const f = fieldsOf(err);
      setErrors(f);
      setFormError(Object.keys(f).length ? null : messageOf(err));
      setBusy(false);
    }
  };

  return (
    <AuthFrame
      title="Welcome to Forest"
      lead={<p>This server is new. Create the first administrator, then Forest walks you through the rest until your first device is enrolled.</p>}
      aside={
        <div className="auth__steps">
          <Rings total={5} done={0} size={72} />
          <h2>What happens next</h2>
          <ol>
            <li>Create your sign-in, here.</li>
            <li>Name your organization and set the server address.</li>
            <li>Choose the platforms you manage.</li>
            <li>Create an enrollment link.</li>
            <li>Enroll your first device.</li>
          </ol>
        </div>
      }
    >
      <form className="auth__form" onSubmit={submit} noValidate>
        <TextField
          label="Setup code"
          name="setup_code"
          autoComplete="off"
          autoCapitalize="characters"
          spellCheck={false}
          className="input--mono"
          value={v.setup_code}
          onChange={set("setup_code")}
          error={errors.setup_code}
          placeholder="ABCDE-12345-ABCDE-12345"
          help="Proves you run this server. Paste it as printed; dashes, spaces and capitals do not matter."
          autoFocus
        />
        <details className="auth__where">
          <summary>Where do I find the setup code?</summary>
          <div>
            <p>Forest prints it in the server log each time it starts, on a line that begins with “Forest setup code”.</p>
            <p>With Docker Compose:</p>
            <pre>docker compose logs forest | grep "setup code"</pre>
            <p>With plain Docker:</p>
            <pre>docker logs forest 2&gt;&amp;1 | grep "setup code"</pre>
          </div>
        </details>
        <TextField label="Your name" name="name" autoComplete="name" optional value={v.name} onChange={set("name")} error={errors.name} />
        <TextField label="Email" type="email" name="email" autoComplete="username" autoCapitalize="off" spellCheck={false} value={v.email} onChange={set("email")} error={errors.email} help="You sign in with this. Forest does not send email." />
        <TextField label="Password" type="password" name="password" autoComplete="new-password" value={v.password} onChange={set("password")} error={errors.password} help="At least 10 characters." />
        {formError ? <Note tone="danger">{formError}</Note> : null}
        <Button type="submit" variant="primary" size="lg" busy={busy}>
          Create administrator
        </Button>
      </form>
    </AuthFrame>
  );
}
