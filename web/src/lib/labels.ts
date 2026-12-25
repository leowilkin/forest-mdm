// Plain-language names for the identifiers the API uses.
import type { IconName } from "../ui/Icon";

interface CommandInfo {
  label: string;
  /** What the confirmation or the form says will happen. */
  description: string;
  icon: IconName;
  /** Needs options before it can be sent. */
  form?: boolean;
  /** Admin only, one device at a time, confirmed by name. */
  danger?: boolean;
}

export const COMMANDS: Record<string, CommandInfo> = {
  refresh: { label: "Refresh inventory", description: "Asks the device to report its details and software now.", icon: "refresh" },
  lock: { label: "Lock", description: "Locks the screen. The person signs in again to continue.", icon: "lock" },
  restart: { label: "Restart", description: "Restarts the device. Unsaved work may be lost.", icon: "power" },
  shutdown: { label: "Shut down", description: "Turns the device off. Someone has to switch it on again by hand.", icon: "power" },
  message: { label: "Send a message", description: "Shows a message on the device's screen.", icon: "message", form: true },
  run_script: { label: "Run a script", description: "Runs a script with administrator rights and reports its output.", icon: "terminal", form: true },
  lost_mode_on: { label: "Turn on Lost Mode", description: "Locks the device and shows a message with how to return it.", icon: "pin", form: true },
  lost_mode_off: { label: "Turn off Lost Mode", description: "Unlocks the device from Lost Mode.", icon: "pin" },
  locate: { label: "Locate", description: "Asks the device for its location.", icon: "pin" },
  clear_passcode: { label: "Clear passcode", description: "Removes the passcode so the person can set a new one, or replaces it with one you choose.", icon: "key", form: true },
  install_app: { label: "Install an app", description: "Installs an app on the device.", icon: "box", form: true },
  raw: { label: "Send a native command", description: "Passes a channel-native command through untouched.", icon: "code", form: true },
  unenroll: { label: "Unenroll", description: "Removes management from the device. Its record and history stay in Forest.", icon: "unlink", danger: true },
  wipe: { label: "Wipe", description: "Erases everything on the device and returns it to factory settings.", icon: "trash", danger: true },
};

export function commandLabel(type: string): string {
  return COMMANDS[type]?.label ?? type.replace(/_/g, " ");
}

export const COMMAND_STATUS: Record<string, { label: string; tone: "ok" | "warn" | "bad" | "info" | "muted" }> = {
  queued: { label: "Queued", tone: "info" },
  sent: { label: "Sent to device", tone: "info" },
  succeeded: { label: "Succeeded", tone: "ok" },
  failed: { label: "Failed", tone: "bad" },
  canceled: { label: "Canceled", tone: "muted" },
  expired: { label: "Expired", tone: "muted" },
};

export const POLICY_STATUS: Record<string, { label: string; tone: "ok" | "warn" | "bad" | "info" | "muted" }> = {
  pending: { label: "Waiting for device", tone: "info" },
  applied: { label: "Applied", tone: "ok" },
  failed: { label: "Failed", tone: "bad" },
  unsupported: { label: "Nothing applies", tone: "muted" },
};

export const DEVICE_STATUS: Record<string, { label: string; tone: "ok" | "warn" | "bad" | "info" | "muted" }> = {
  enrolled: { label: "Enrolled", tone: "ok" },
  pending: { label: "Waiting for approval", tone: "warn" },
  unenrolled: { label: "Unenrolled", tone: "muted" },
};

const CHANNELS: Record<string, string> = {
  agent: "Forest agent",
  apple: "Apple MDM",
  windows: "Windows MDM",
  android: "Android management",
};

export function channelLabel(id: string): string {
  return CHANNELS[id] ?? id;
}

export const ROLE_LABEL: Record<string, string> = { viewer: "Viewer", operator: "Operator", admin: "Admin" };
export const ROLE_HELP: Record<string, string> = {
  viewer: "Can see everything, change nothing.",
  operator: "Can act on devices: send commands, run scripts, manage group members.",
  admin: "Can change everything, including policies, users and setup.",
};

/** Turns an audit action (operation id) into a sentence fragment. */
export function actionLabel(action: string): string {
  const known: Record<string, string> = {
    "devices.command": "Sent a command",
    "devices.update": "Edited a device",
    "devices.delete": "Deleted a device record",
    "commands.bulk": "Sent a command to several devices",
    "commands.cancel": "Canceled a command",
    "groups.create": "Created a group",
    "groups.update": "Changed a group",
    "groups.delete": "Deleted a group",
    "groups.add_devices": "Added devices to a group",
    "groups.remove_devices": "Removed devices from a group",
    "policies.create": "Created a policy",
    "policies.update": "Changed a policy",
    "policies.delete": "Deleted a policy",
    "enrollment_tokens.create": "Created an enrollment link",
    "enrollment_tokens.revoke": "Revoked an enrollment link",
    "enrollment_tokens.delete": "Deleted an enrollment link",
    "scripts.create": "Saved a script",
    "scripts.update": "Changed a script",
    "scripts.delete": "Deleted a script",
    "scripts.run": "Ran a script",
    "users.create": "Added a user",
    "users.update": "Changed a user",
    "users.delete": "Removed a user",
    "api_tokens.create": "Created an API token",
    "api_tokens.delete": "Revoked an API token",
    "settings.update": "Changed instance settings",
    "setup.create_admin": "Created the first administrator",
    "auth.change_password": "Changed their password",
    "auth.login": "Signed in",
    "devices.enroll": "Device enrolled",
    "devices.unenroll": "Device unenrolled",
  };
  if (known[action]) return known[action];
  const [area, verb = ""] = action.split(/\.(.*)/s);
  return `${verb.replace(/[._]/g, " ")} (${area.replace(/_/g, " ")})`.trim();
}
