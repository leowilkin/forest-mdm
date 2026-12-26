import { describe, expect, it } from "vitest";
import type { ChannelInfo, Device } from "../api/types";
import { canBeOneDevice, connectableChannels } from "./channels";

const channel = (id: string, platforms: string[], ready = true) => ({ id, name: id, ready, platforms }) as unknown as ChannelInfo;
const CHANNELS = [channel("agent", ["linux", "macos", "windows", "android"]), channel("apple", ["macos", "ios"]), channel("android", ["android"]), channel("windows", ["windows"], false)];

const device = (platform: string, ...connected: string[]) => ({ platform, channels: connected.map((c) => ({ channel: c })) }) as unknown as Device;
const ids = (list: ChannelInfo[]) => list.map((c) => c.id);

describe("connecting one more channel", () => {
  it("offers a Mac in Apple MDM the agent, and the other way round", () => {
    expect(ids(connectableChannels(device("macos", "apple"), CHANNELS))).toEqual(["agent"]);
    expect(ids(connectableChannels(device("macos", "agent"), CHANNELS))).toEqual(["apple"]);
  });

  it("offers nothing a device already has, and nothing that is not set up", () => {
    expect(connectableChannels(device("macos", "apple", "agent"), CHANNELS)).toEqual([]);
    expect(connectableChannels(device("windows", "agent"), CHANNELS)).toEqual([]);
  });

  it("offers an Android device no second channel: Android is managed one way at a time", () => {
    expect(connectableChannels(device("android", "agent"), CHANNELS)).toEqual([]);
    expect(connectableChannels(device("android", "android"), CHANNELS)).toEqual([]);
  });
});

describe("merging two records", () => {
  it("two connected Android records are not one device", () => {
    expect(canBeOneDevice(device("android", "agent"), device("android", "android"))).toBe(false);
  });

  it("an Android record whose device has left can still be merged", () => {
    expect(canBeOneDevice(device("android", "agent"), device("android"))).toBe(true);
    expect(canBeOneDevice(device("android"), device("android", "android"))).toBe(true);
  });

  it("a Mac enrolled through two channels is one device", () => {
    expect(canBeOneDevice(device("macos", "apple"), device("macos", "agent"))).toBe(true);
  });
});
