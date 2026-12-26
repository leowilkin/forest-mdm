// Which channels a device can have at the same time.
import type { ChannelInfo, Device } from "../api/types";
import { arr } from "../api/types";

type Connected = Pick<Device, "platform" | "channels">;

/**
 * True for a platform that can be managed through one channel only.
 *
 * Android: Android Enterprise and the Forest agent each take the device during
 * its first setup (Android allows one device owner), so a connected Android
 * device cannot gain the other one. The server refuses it too.
 */
export function oneChannelOnly(platform: string): boolean {
  return platform === "android";
}

/** The ready channels that can be connected to this device as one more way to manage it. */
export function connectableChannels(device: Connected, channels: readonly ChannelInfo[]): ChannelInfo[] {
  const have = new Set(arr(device.channels).map((c) => c.channel));
  if (oneChannelOnly(device.platform) && have.size > 0) return [];
  return channels.filter((c) => c.ready && arr(c.platforms).includes(device.platform as never) && !have.has(c.id));
}

/** False when two records cannot be one device because each is a live connection of a one-channel platform. */
export function canBeOneDevice(a: Connected, b: Connected): boolean {
  return !(oneChannelOnly(a.platform) && arr(a.channels).length > 0 && arr(b.channels).length > 0);
}
