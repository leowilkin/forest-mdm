// A pretend Forest agent, for seeding a development server and for the
// end-to-end tests. It speaks the real agent protocol (enroll, check in,
// report results) so the console shows what it would show for real devices.
// Everything in here is fictional and nothing leaves the machine it runs on.

export interface FakeSpec {
  platform: "macos" | "windows" | "linux";
  hostname: string;
  serial?: string;
  hardware_uuid?: string;
  model?: string;
  manufacturer?: string;
  os_version?: string;
  facts?: Record<string, unknown>;
  software?: { name: string; version?: string; source?: string; vendor?: string }[];
}

export interface FakeDevice {
  base: string;
  deviceId: string;
  secret: string;
  installId: string;
  spec: FakeSpec;
}

export interface AgentCommand {
  id: string;
  type: string;
  payload?: Record<string, unknown>;
}

export interface AgentPolicy {
  id: string;
  name: string;
  version: number;
  settings: string[];
}

export interface CheckinReply {
  commands: AgentCommand[];
  policies?: AgentPolicy[];
  policy_hash: string;
  interval_seconds: number;
}

async function post<T>(url: string, body: unknown, headers: Record<string, string> = {}): Promise<T> {
  const res = await fetch(url, { method: "POST", headers: { "Content-Type": "application/json", ...headers }, body: JSON.stringify(body) });
  const text = await res.text();
  if (!res.ok) throw new Error(`${url} answered ${res.status}: ${text}`);
  return (text ? JSON.parse(text) : undefined) as T;
}

/** Refuses anything but this machine, so a typo can never seed a real server. */
export function assertLocal(base: string): void {
  const host = new URL(base).hostname;
  if (host !== "127.0.0.1" && host !== "localhost" && host !== "[::1]") {
    throw new Error(`The fake agent only talks to a server on this machine, not ${host}.`);
  }
}

let counter = 0;

/** Enrolls a pretend device with an enrollment link's secret. */
export async function enroll(base: string, token: string, spec: FakeSpec): Promise<FakeDevice> {
  assertLocal(base);
  const installId = `fake-${Date.now().toString(36)}-${(counter++).toString(36)}-${spec.hostname}`;
  const out = await post<{ device_id: string; secret: string }>(`${base}/agent/v1/enroll`, {
    token,
    install_id: installId,
    platform: spec.platform,
    hostname: spec.hostname,
    serial: spec.serial,
    hardware_uuid: spec.hardware_uuid,
    model: spec.model,
    manufacturer: spec.manufacturer,
    os_version: spec.os_version,
    agent_version: "0.0.0-fake",
  });
  return { base, deviceId: out.device_id, secret: out.secret, installId, spec };
}

/** One check-in. Send facts and software on the first; results and policy reports when there are any. */
export async function checkin(
  dev: FakeDevice,
  body: {
    facts?: Record<string, unknown>;
    software?: FakeSpec["software"];
    results?: { id: string; ok: boolean; exit_code?: number; output?: string; error?: string }[];
    policies?: { id: string; version: number; ok: boolean; detail?: string }[];
    policy_hash?: string;
  } = {},
): Promise<CheckinReply> {
  return post<CheckinReply>(`${dev.base}/agent/v1/checkin`, body, { Authorization: `Bearer ${dev.secret}`, "X-Forest-Install": dev.installId });
}

/** The first check-in of a device: everything it knows about itself. */
export function report(dev: FakeDevice): Promise<CheckinReply> {
  const s = dev.spec;
  return checkin(dev, {
    facts: { hostname: s.hostname, os_version: s.os_version, agent_version: "0.0.0-fake", ...s.facts },
    software: s.software,
  });
}

/** What a real agent would answer to a command, made up. */
export function answer(cmd: AgentCommand): { id: string; ok: boolean; exit_code?: number; output?: string; error?: string } {
  if (cmd.type === "run_script") {
    const script = String(cmd.payload?.script ?? "");
    if (script.includes("exit 1")) return { id: cmd.id, ok: false, exit_code: 1, output: "something went wrong\n", error: "the script exited with code 1" };
    return { id: cmd.id, ok: true, exit_code: 0, output: script.includes("uptime") ? " 09:41  up 3 days,  2:17, 1 user, load averages: 1.02 0.94 0.90\n" : `ran: ${script.split("\n")[0]}\n` };
  }
  return { id: cmd.id, ok: true };
}

/**
 * Checks in, answers every waiting command and reports on policies, the way
 * the agent's loop does. Returns the commands it answered.
 * policyOk decides what the device says about each policy (default: applied).
 */
export async function work(dev: FakeDevice, policyOk: (p: AgentPolicy) => { ok: boolean; detail?: string } = () => ({ ok: true })): Promise<AgentCommand[]> {
  const first = await checkin(dev);
  const results = first.commands.map(answer);
  const policies = (first.policies ?? []).map((p) => ({ id: p.id, version: p.version, ...policyOk(p) }));
  if (results.length > 0 || policies.length > 0) {
    await checkin(dev, { results, policies, policy_hash: first.policy_hash });
  }
  return first.commands;
}
