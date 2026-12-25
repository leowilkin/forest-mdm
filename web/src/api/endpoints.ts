// Typed wrappers for every operation the console uses. Request and response
// shapes come from the generated schema through ./types.
import { request } from "./client";
import type * as T from "./types";
import type { Body, Item, Ok, Query } from "./types";

const get = <R>(path: string, query?: object, quiet401 = false) =>
  request<R>("GET", path, { query: query as Record<string, string | number | boolean | undefined>, quiet401 });
const send = <R>(method: string, path: string, body?: unknown) => request<R>(method, path, { body });

async function page<E>(path: string, query?: object): Promise<T.Page<E>> {
  const p = await get<{ items: E[] | null; total: number }>(path, query);
  return { items: p.items ?? [], total: p.total ?? 0 };
}

const id = encodeURIComponent;

export const api = {
  setupStatus: () => get<T.SetupStatus>("/setup/status"),
  createAdmin: (b: Body<"setup.create_admin">) => send<Ok<"setup.create_admin">>("POST", "/setup/admin", b),
  guides: () => page<T.Guide>("/setup/guides"),
  guide: (guideId: string) => get<T.Guide>(`/setup/guides/${id(guideId)}`),

  login: (b: Body<"auth.login">) => send<Ok<"auth.login">>("POST", "/auth/login", b),
  logout: () => send<void>("POST", "/auth/logout"),
  me: () => get<T.Me>("/auth/me", undefined, true),
  changePassword: (b: Body<"auth.change_password">) => send<void>("POST", "/auth/password", b),

  settings: () => get<T.Settings>("/settings"),
  updateSettings: (b: Body<"settings.update">) => send<T.Settings>("PATCH", "/settings", b),
  server: () => get<T.ServerInfo>("/server"),

  devices: (q: Query<"devices.list"> = {}) => page<T.Device>("/devices", q),
  deviceSummary: () => get<T.DeviceSummary>("/devices/summary"),
  device: (deviceId: string) => get<T.Device>(`/devices/${id(deviceId)}`),
  updateDevice: (deviceId: string, b: Omit<Body<"devices.update">, "id">) => send<T.Device>("PATCH", `/devices/${id(deviceId)}`, b),
  mergeDevice: (deviceId: string, sourceId: string) => send<T.Device>("POST", `/devices/${id(deviceId)}/merge`, { source_id: sourceId }),
  deleteDevice: (deviceId: string) => send<void>("DELETE", `/devices/${id(deviceId)}`),
  deviceSoftware: (deviceId: string) => page<T.Software>(`/devices/${id(deviceId)}/software`),
  deviceCompliance: (deviceId: string) => get<T.Compliance>(`/devices/${id(deviceId)}/compliance`),
  sendCommand: (deviceId: string, b: Omit<Body<"devices.command">, "id">) =>
    send<T.Command>("POST", `/devices/${id(deviceId)}/commands`, b),

  commands: (q: Query<"commands.list"> = {}) => page<T.Command>("/commands", q),
  bulkCommand: (b: Body<"commands.bulk">) => send<T.BulkResult>("POST", "/commands", b),
  cancelCommand: (commandId: string) => send<T.Command>("POST", `/commands/${id(commandId)}/cancel`),

  software: (q: Query<"software.list"> = {}) => page<T.SoftwareTitle>("/software", q),

  people: (q: Query<"people.list"> = {}) => page<T.Person>("/people", q),
  person: (personId: string) => get<T.Person>(`/people/${id(personId)}`),
  createPerson: (b: Body<"people.create">) => send<T.Person>("POST", "/people", b),
  updatePerson: (personId: string, b: Omit<Body<"people.update">, "id">) => send<T.Person>("PATCH", `/people/${id(personId)}`, b),
  deletePerson: (personId: string) => send<void>("DELETE", `/people/${id(personId)}`),
  unmatchedLabels: () => page<T.OwnerLabel>("/people/unmatched-labels"),
  assignLabel: (label: string, to: { person_id: string } | { team_id: string }) => send<Ok<"people.assign_label">>("POST", "/people/assign-label", { label, ...to }),

  teams: () => page<T.Team>("/teams"),
  team: (teamId: string) => get<T.Team>(`/teams/${id(teamId)}`),
  createTeam: (b: Body<"teams.create">) => send<T.Team>("POST", "/teams", b),
  updateTeam: (teamId: string, b: Omit<Body<"teams.update">, "id">) => send<T.Team>("PATCH", `/teams/${id(teamId)}`, b),
  deleteTeam: (teamId: string) => send<void>("DELETE", `/teams/${id(teamId)}`),
  addTeamPeople: (teamId: string, personIds: string[]) => send<T.Team>("POST", `/teams/${id(teamId)}/people`, { person_ids: personIds }),
  removeTeamPeople: (teamId: string, personIds: string[]) => send<T.Team>("POST", `/teams/${id(teamId)}/people/remove`, { person_ids: personIds }),

  groups: () => page<T.Group>("/groups"),
  group: (groupId: string) => get<T.Group>(`/groups/${id(groupId)}`),
  createGroup: (b: Body<"groups.create">) => send<T.Group>("POST", "/groups", b),
  updateGroup: (groupId: string, b: Omit<Body<"groups.update">, "id">) => send<T.Group>("PATCH", `/groups/${id(groupId)}`, b),
  deleteGroup: (groupId: string) => send<void>("DELETE", `/groups/${id(groupId)}`),
  addGroupDevices: (groupId: string, deviceIds: string[]) =>
    send<T.Group>("POST", `/groups/${id(groupId)}/devices`, { device_ids: deviceIds }),
  removeGroupDevices: (groupId: string, deviceIds: string[]) =>
    send<T.Group>("POST", `/groups/${id(groupId)}/devices/remove`, { device_ids: deviceIds }),

  policies: () => page<T.Policy>("/policies"),
  policy: (policyId: string) => get<T.Policy>(`/policies/${id(policyId)}`),
  createPolicy: (b: Body<"policies.create">) => send<T.Policy>("POST", "/policies", b),
  updatePolicy: (policyId: string, b: Omit<Body<"policies.update">, "id">) => send<T.Policy>("PATCH", `/policies/${id(policyId)}`, b),
  deletePolicy: (policyId: string) => send<void>("DELETE", `/policies/${id(policyId)}`),
  policyStatus: (policyId: string) => page<T.PolicyStatus>(`/policies/${id(policyId)}/status`),
  capabilities: () => get<T.Capabilities>("/capabilities"),
  channels: () => page<T.ChannelInfo>("/channels"),

  enrollmentTokens: () => page<T.EnrollmentToken>("/enrollment-tokens"),
  createEnrollmentToken: (b: Body<"enrollment_tokens.create">) => send<T.EnrollmentToken>("POST", "/enrollment-tokens", b),
  revokeEnrollmentToken: (tokenId: string) => send<T.EnrollmentToken>("POST", `/enrollment-tokens/${id(tokenId)}/revoke`),
  deleteEnrollmentToken: (tokenId: string) => send<void>("DELETE", `/enrollment-tokens/${id(tokenId)}`),
  enrollmentInfo: (secret: string) => get<T.EnrollmentInfo>(`/enroll/${id(secret)}`, undefined, true),

  scripts: () => page<T.Script>("/scripts"),
  createScript: (b: Body<"scripts.create">) => send<T.Script>("POST", "/scripts", b),
  updateScript: (scriptId: string, b: Omit<Body<"scripts.update">, "id">) => send<T.Script>("PUT", `/scripts/${id(scriptId)}`, b),
  deleteScript: (scriptId: string) => send<void>("DELETE", `/scripts/${id(scriptId)}`),
  runScript: (scriptId: string, b: Omit<Body<"scripts.run">, "id">) => send<Ok<"scripts.run">>("POST", `/scripts/${id(scriptId)}/run`, b),

  apps: () => page<T.AppItem>("/apps"),
  app: (appId: string) => get<T.App>(`/apps/${id(appId)}`),
  appInstalls: (appId: string) => page<T.AppInstall>(`/apps/${id(appId)}/installs`),
  renameApp: (appId: string, name: string) => send<T.AppItem>("POST", `/apps/${id(appId)}/rename`, { name }),
  deleteApp: (appId: string) => send<void>("DELETE", `/apps/${id(appId)}`),
  deleteAppVersion: (appId: string, versionId: string) => send<void>("DELETE", `/apps/${id(appId)}/versions/${id(versionId)}`),
  deviceApps: (deviceId: string) => page<T.AppInstall>(`/devices/${id(deviceId)}/apps`),

  users: () => page<T.User>("/users"),
  createUser: (b: Body<"users.create">) => send<T.User>("POST", "/users", b),
  updateUser: (userId: string, b: Omit<Body<"users.update">, "id">) => send<T.User>("PATCH", `/users/${id(userId)}`, b),
  deleteUser: (userId: string) => send<void>("DELETE", `/users/${id(userId)}`),

  apiTokens: () => page<T.ApiToken>("/api-tokens"),
  createApiToken: (b: Body<"api_tokens.create">) => send<T.NewApiToken>("POST", "/api-tokens", b),
  deleteApiToken: (tokenId: string) => send<void>("DELETE", `/api-tokens/${id(tokenId)}`),

  // The Android channel's own operations, used by the held-devices panel on its setup page.
  androidStatus: () => get<Ok<"android.status">>("/android/status"),
  androidAcceptHeld: (device: string) => send<Ok<"android.devices.accept">>("POST", `/android/held/${id(device)}/accept`),
  /** erase must be true for any device that is not positively a personal work profile; the server refuses otherwise. */
  androidRemoveHeld: (device: string, erase: boolean) => send<void>("DELETE", `/android/held/${id(device)}${erase ? "?erase=true" : ""}`),

  audit: (q: Query<"audit.list"> = {}) => page<Item<"audit.list">>("/audit", q),
};
