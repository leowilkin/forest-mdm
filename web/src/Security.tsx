import { useEffect, useState, type ReactNode } from "react";
import { messageOf, request, setVerifier } from "./api/client";
import { Button, Card, CopyField, Loading, Note } from "./ui/core";
import { TextField } from "./ui/form";
import { Dialog } from "./ui/Dialog";
import { QRCode } from "./guide/QR";
import { useSignOut } from "./session";

type State = {
  required: boolean;
  totp: boolean;
  passkeys: number;
  minutes: number;
  codes?: string[];
  options?: string;
  uri?: string;
  sessions?: { id: string; created: number; current: boolean }[];
};
function security(action: string, fields: Record<string, unknown> = {}) {
  return request<State>("POST", "/auth/security", { body: { action, ...fields } });
}
async function passkey(create: boolean, grant: string) {
  if (!window.PublicKeyCredential || !PublicKeyCredential.parseRequestOptionsFromJSON)
    throw new Error("Use a current browser over HTTPS for passkeys.");
  const start = await security(create ? "register" : "login");
  const options = JSON.parse(start.options!).publicKey;
  const key = create
    ? await navigator.credentials.create({ publicKey: PublicKeyCredential.parseCreationOptionsFromJSON(options) })
    : await navigator.credentials.get({ publicKey: PublicKeyCredential.parseRequestOptionsFromJSON(options) });
  if (!key) throw new Error("Passkey cancelled.");
  return security(create ? "create" : "assert", { credential: JSON.stringify(key), grant });
}

type Prompt = { grant: string; finish: (ok: boolean) => void };
export function SecurityGate({ children }: { children: ReactNode }) {
  const [prompt, setPrompt] = useState<Prompt>();
  const [status, setStatus] = useState<State>();
  const [error, setError] = useState("");
  const signOut = useSignOut();
  useEffect(() => {
    let active = true;
    security("status")
      .then((s) => {
        if (!active) return;
        if (s && typeof s.required === "boolean") setStatus(s);
        else setError("The server sent an empty answer about your account security. Reload the page, and check the server log if it keeps happening.");
      })
      .catch((e) => {
        if (active) setError(messageOf(e));
      });
    setVerifier((grant) => new Promise((resolve) => setPrompt({ grant, finish: resolve })));
    return () => {
      active = false;
      setVerifier(null);
    };
  }, []);
  useEffect(() => {
    if (!status || status.required) return;
    let last = 0;
    function touch() {
      if (Date.now() - last < 15000) return;
      last = Date.now();
      void security("activity").catch(() => {
        last = 0;
      });
    }
    const events = ["pointerdown", "keydown", "wheel", "touchstart"];
    events.forEach((event) => window.addEventListener(event, touch));
    // Even a dashboard with no polling must lock when the session expires.
    const timer = window.setInterval(() => void security("status").catch(() => {}), 30000);
    return () => {
      events.forEach((event) => window.removeEventListener(event, touch));
      window.clearInterval(timer);
    };
  }, [status]);
  function close(ok: boolean) {
    prompt?.finish(ok);
    setPrompt(undefined);
  }
  return (
    <>
      {status && !status.required ? (
        children
      ) : (
        <main style={{ maxWidth: 540, margin: "5vh auto", padding: 20 }}>
          {error && <Note tone="danger">{error}</Note>}
          {!status && !error && <Loading label="Checking account security" />}
          {status && <SecurityPanel initial={status} done={() => location.reload()} />}
          <Button onClick={() => void signOut()}>Sign out</Button>
        </main>
      )}
      {prompt && (
        <Dialog open title="Verify your identity" onClose={() => close(false)}>
          {prompt.grant && <p>This action requires a new verification every time.</p>}
          <SecurityPanel prompt={prompt} done={() => close(true)} />
        </Dialog>
      )}
    </>
  );
}

export function SecurityPanel({ initial, prompt, done }: { initial?: State; prompt?: Prompt; done?: () => void }) {
  const [state, setState] = useState(initial);
  const [code, setCode] = useState("");
  const [uri, setURI] = useState("");
  const [codes, setCodes] = useState<string[]>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [minutes, setMinutes] = useState("");
  useEffect(() => {
    if (!initial)
      security("status")
        .then(setState)
        .catch((e) => setError(messageOf(e)));
  }, [initial]);
  const grant = prompt?.grant ?? "";
  async function run(action: string, fields: Record<string, unknown> = {}) {
    setBusy(true);
    setError("");
    try {
      const result =
        action === "create" || action === "assert"
          ? await passkey(action === "create", grant)
          : await security(action, fields);
      setCode("");
      setURI(result.uri ?? "");
      if (result.codes) {
        setCodes(result.codes);
        return;
      }
      if (prompt || action === "verify" || action === "assert") {
        done?.();
        return;
      }
      setState(await security("status"));
    } catch (e) {
      setError(messageOf(e));
    } finally {
      setBusy(false);
    }
  }
  const enabled = state && (state.totp || state.passkeys > 0);
  const verify = prompt || (state?.required && enabled);
  const password = verify && !enabled;
  const action = (label: string, id: string, confirm = false) => (
    <Button
      disabled={busy}
      onClick={() => {
        if (!confirm || window.confirm(label + "? This signs out other sessions and replaces recovery codes."))
          void run(id);
      }}
    >
      {label}
    </Button>
  );
  return (
    <Card title={prompt ? "Confirm access" : "Account security"}>
      <div className="auth__form">
        {error && <Note tone="danger">{error}</Note>}
        {codes ? (
          <>
            <p>
              Save these single-use recovery codes outside Forest. They replace all previous codes and will only appear
              once.
            </p>
            <CopyField label="Recovery codes" value={codes.join("\n")} />
            <Button
              onClick={() => {
                if (done) done();
                else {
                  setCodes(undefined);
                  void security("status").then(setState);
                }
              }}
            >
              I saved my codes
            </Button>
          </>
        ) : (
          state &&
          (verify || uri ? (
            <>
              {uri && (
                <>
                  <p>Scan in your authenticator app or enter the secret manually.</p>
                  <QRCode value={uri} label="Authenticator setup" />
                  <CopyField label="Setup secret" value={new URL(uri).searchParams.get("secret")!} />
                </>
              )}
              {verify && state.passkeys > 0 && action("Use a passkey", "assert")}
              <form
                className="auth__form"
                onSubmit={(e) => {
                  e.preventDefault();
                  void run(uri ? "confirm" : "verify", { code, grant });
                }}
              >
                <TextField
                  label={
                    password
                      ? "Current password"
                      : uri
                        ? "Six-digit code"
                        : state.totp
                          ? "Authenticator or recovery code"
                          : "Recovery code"
                  }
                  autoComplete={password ? "current-password" : "one-time-code"}
                  type={password ? "password" : "text"}
                  value={code}
                  onChange={(e) => setCode(e.target.value)}
                  required
                />
                <Button type="submit" busy={busy} variant="primary">
                  Verify
                </Button>
              </form>
              {uri && <Button onClick={() => setURI("")}>Cancel</Button>}
            </>
          ) : (
            <>
              {state.required && <p>Administrators must add a second factor. Confirm your password when prompted.</p>}
              <p>
                {state.passkeys} passkeys · Authenticator {state.totp ? "on" : "off"}
              </p>
              {action("Add a passkey", "create")}
              {action(state.totp ? "Replace authenticator" : "Add authenticator app", "totp")}
              {state.totp && action("Remove authenticator", "remove_totp", true)}
              {state.passkeys > 0 && action("Remove all passkeys", "remove_keys", true)}
              {enabled && action("Replace recovery codes", "recovery", true)}
              {!state.required && (
                <>
                  <TextField
                    type="number"
                    min={5}
                    max={480}
                    label="Sign out after inactivity (minutes)"
                    value={minutes || String(state.minutes)}
                    onChange={(e) => setMinutes(e.target.value)}
                  />
                  <Button disabled={busy || !minutes} onClick={() => void run("timeout", { minutes: Number(minutes) })}>
                    Save timeout
                  </Button>
                  <h3>Active sessions</h3>
                  {state.sessions?.map((s) => (
                    <div key={s.id}>
                      {new Date(s.created).toLocaleString()}{" "}
                      {s.current ? (
                        " · This session"
                      ) : (
                        <Button disabled={busy} onClick={() => void run("revoke", { session: s.id })}>
                          Sign out session
                        </Button>
                      )}
                    </div>
                  ))}
                </>
              )}
            </>
          ))
        )}
      </div>
    </Card>
  );
}
