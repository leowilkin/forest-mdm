import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import { CommandDialog, Fields, commandRole } from "./commands";

type Devices = Parameters<typeof CommandDialog>[0]["devices"];

function open(type: string, devices: Devices, role = "admin") {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(["me"], { id: "u1", email: "admin@example.test", role });
  const onClose = vi.fn();
  render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <CommandDialog type={type} devices={devices} onClose={onClose} />
      </MemoryRouter>
    </QueryClientProvider>,
  );
  return onClose;
}

function stubSend() {
  const fetchMock = vi.fn(async () => new Response(JSON.stringify({ id: "c1", type: "wipe", status: "queued" }), { status: 200, headers: { "Content-Type": "application/json" } }));
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

afterEach(() => vi.unstubAllGlobals());

const amapi = { channel: "android", external_id: "ext-0001", enrolled_at: "2026-01-01T00:00:00Z", last_seen_at: "2026-01-01T00:00:00Z" };
const agent = { ...amapi, channel: "agent", external_id: "ext-0002" };

function sentBody(fetchMock: ReturnType<typeof stubSend>): unknown {
  const [, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
  return JSON.parse(init.body as string);
}

describe("destructive commands", () => {
  it("wipe names the device, says what is lost, and stays locked until the device name is typed", async () => {
    const fetchMock = stubSend();
    open("wipe", [{ id: "d1", name: "studio-mac", platform: "macos" }]);
    const dialog = screen.getByRole("dialog");
    expect(dialog).toHaveTextContent("studio-mac?");
    expect(dialog).toHaveTextContent("Everything on studio-mac will be erased. This cannot be undone or canceled once the device receives it.");

    const confirm = () => screen.getByRole("button", { name: /Wipe this device/ });
    expect(confirm()).toHaveAttribute("aria-disabled", "true");
    expect(confirm()).toHaveTextContent("Type studio-mac to continue");
    const box = screen.getByLabelText("Type the device name (studio-mac) to confirm");
    await userEvent.type(box, "studio");
    expect(confirm()).toHaveAttribute("aria-disabled", "true");
    await userEvent.click(confirm());
    expect(fetchMock).not.toHaveBeenCalled();

    await userEvent.type(box, "-mac");
    expect(confirm()).not.toHaveAttribute("aria-disabled", "true");
    await userEvent.click(confirm());
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe("/api/v1/devices/d1/commands");
    expect(JSON.parse(init.body as string)).toEqual({ type: "wipe" });
  });

  it("says plainly that wiping a personal Android phone only removes the work profile", () => {
    open("wipe", [{ id: "d2", name: "pixel-personal", platform: "android", channels: [amapi], facts: { supervised: false, extra: { android_ownership: "PERSONALLY_OWNED" } } }]);
    expect(screen.getByRole("dialog")).toHaveTextContent("Personal apps and data are not touched; Forest cannot erase the whole phone.");
    expect(screen.getByRole("button", { name: /Remove the work profile/ })).toHaveAttribute("aria-disabled", "true");
  });

  it("does not promise the rest of the device is kept when a work profile device is not reported as personally owned", () => {
    open("wipe", [{ id: "d2", name: "pixel-shared", platform: "android", channels: [amapi], facts: { supervised: false, extra: { android_ownership: "COMPANY_OWNED" } } }]);
    expect(screen.getByRole("dialog")).toHaveTextContent("Forest cannot promise that the rest of the device is kept");
    expect(screen.getByRole("dialog")).not.toHaveTextContent("Personal apps and data are not touched");
    expect(screen.getByRole("button", { name: /Wipe this device/ })).toHaveAttribute("aria-disabled", "true");
  });

  it("wiping an Android device run by the Forest agent erases it, whatever it reports", () => {
    open("wipe", [{ id: "d2", name: "tablet-lab", platform: "android", channels: [agent], facts: { supervised: false } }]);
    expect(screen.getByRole("dialog")).toHaveTextContent("Everything on tablet-lab will be erased.");
  });

  it("unenrolling a fully managed Android device warns that it erases, asks for the name, and sends erase", async () => {
    const fetchMock = stubSend();
    open("unenroll", [{ id: "d3", name: "kiosk-lobby", platform: "android", channels: [amapi], facts: { supervised: true } }]);
    expect(screen.getByRole("dialog")).toHaveTextContent("unenrolling it factory-resets it");
    expect(screen.getByRole("button", { name: /Unenroll and erase/ })).toHaveAttribute("aria-disabled", "true");
    await userEvent.type(screen.getByLabelText("Type the device name (kiosk-lobby) to confirm"), "kiosk-lobby");
    await userEvent.click(screen.getByRole("button", { name: /Unenroll and erase/ }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    expect(sentBody(fetchMock)).toEqual({ type: "unenroll", payload: { erase: true } });
  });

  it("unenrolling an Android device run by the Forest agent erases nothing and says so", async () => {
    const fetchMock = stubSend();
    // The agent reports supervised because it is device owner; that must not be read as "erased on unenroll".
    open("unenroll", [{ id: "d4", name: "tablet-lab", platform: "android", channels: [agent], facts: { supervised: true } }]);
    const dialog = screen.getByRole("dialog");
    expect(dialog).toHaveTextContent("gives up device ownership. Nothing on the device is erased");
    expect(dialog).toHaveTextContent("has to be factory-reset and enrolled from its first setup screen");
    expect(dialog).not.toHaveTextContent("factory-resets it");
    expect(screen.queryByLabelText(/Type the device name/)).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Unenroll" }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    expect(sentBody(fetchMock)).toEqual({ type: "unenroll" });
  });

  it("an Android device on both channels is unenrolled through Android management, so the erase warning stays", () => {
    open("unenroll", [{ id: "d5", name: "kiosk-lobby", platform: "android", channels: [agent, amapi], facts: { supervised: true } }]);
    expect(screen.getByRole("dialog")).toHaveTextContent("unenrolling it factory-resets it");
    expect(screen.getByRole("button", { name: /Unenroll and erase/ })).toHaveAttribute("aria-disabled", "true");
  });

  it("unenrolling a personal Android phone removes only the work profile and sends no erase", async () => {
    const fetchMock = stubSend();
    open("unenroll", [{ id: "d6", name: "pixel-personal", platform: "android", channels: [amapi], facts: { supervised: false, extra: { android_ownership: "PERSONALLY_OWNED" } } }]);
    expect(screen.getByRole("dialog")).toHaveTextContent("Unenrolling it removes the work profile and everything in it. Personal apps and data are not touched.");
    await userEvent.type(screen.getByLabelText("Type the device name (pixel-personal) to confirm"), "pixel-personal");
    await userEvent.click(screen.getByRole("button", { name: /Unenroll and remove the work profile/ }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    expect(sentBody(fetchMock)).toEqual({ type: "unenroll" });
  });

  it("warns that unenrolling may erase when Google has not said the device is personally owned", async () => {
    const fetchMock = stubSend();
    open("unenroll", [{ id: "d7", name: "pixel-shared", platform: "android", channels: [amapi], facts: { supervised: false, extra: { android_ownership: "COMPANY_OWNED" } } }]);
    expect(screen.getByRole("dialog")).toHaveTextContent("may erase the whole device and not only a work profile");
    await userEvent.type(screen.getByLabelText("Type the device name (pixel-shared) to confirm"), "pixel-shared");
    await userEvent.click(screen.getByRole("button", { name: /Unenroll, even if it erases/ }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    expect(sentBody(fetchMock)).toEqual({ type: "unenroll", payload: { erase: true } });
  });

  it("claims no erase and sends none when it is not known what manages an Android device", async () => {
    const fetchMock = stubSend();
    open("unenroll", [{ id: "d8", name: "tablet-spare", platform: "android", facts: { supervised: true } }]);
    expect(screen.getByRole("dialog")).toHaveTextContent("tablet-spare will stop being managed");
    expect(screen.getByRole("dialog")).not.toHaveTextContent("eras");
    await userEvent.click(screen.getByRole("button", { name: "Unenroll" }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    expect(sentBody(fetchMock)).toEqual({ type: "unenroll" });
  });

  it("unenrolling a Mac only removes management", () => {
    open("unenroll", [{ id: "d1", name: "studio-mac", platform: "macos", channels: [{ ...amapi, channel: "apple" }, agent], facts: { supervised: true } }]);
    expect(screen.getByRole("dialog")).toHaveTextContent("studio-mac will stop being managed: policies are removed");
    expect(screen.queryByLabelText(/Type the device name/)).toBeNull();
  });

  it("an ordinary command needs no typing", () => {
    open("lock", [{ id: "d1", name: "studio-mac", platform: "macos" }]);
    expect(screen.getByRole("button", { name: "Lock" })).not.toHaveAttribute("aria-disabled", "true");
    expect(screen.queryByLabelText(/Type the device name/)).toBeNull();
  });

  it("knows which commands are for administrators only", () => {
    expect(["run_script", "raw", "install_app", "wipe", "unenroll"].map(commandRole)).toEqual(Array(5).fill("admin"));
    expect(["lock", "restart", "message", "refresh"].map(commandRole)).toEqual(Array(4).fill("operator"));
  });
});

describe("Lost Mode", () => {
  const submit = () => userEvent.click(screen.getByRole("button", { name: "Turn on Lost Mode" }));

  it("accepts a phone number alone, as the API does", async () => {
    const fetchMock = stubSend();
    open("lost_mode_on", [{ id: "d1", name: "ipad-cart-1", platform: "ipados" }]);
    await userEvent.type(screen.getByLabelText(/Phone number to call/), "+1 555 0100");
    await submit();
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    expect(sentBody(fetchMock)).toEqual({ type: "lost_mode_on", payload: { phone: "+1 555 0100" } });
  });

  it("asks an Apple device for a message or a phone number; a footnote alone is not enough", async () => {
    const fetchMock = stubSend();
    open("lost_mode_on", [{ id: "d1", name: "ipad-cart-1", platform: "ipados" }]);
    expect(screen.getByRole("dialog")).toHaveTextContent("Enter a message, a phone number, or both.");
    await userEvent.type(screen.getByLabelText(/Footnote/), "Asset 0001");
    await submit();
    expect(screen.getByRole("dialog")).toHaveTextContent("Enter a message or a phone number to show on the lock screen.");
    expect(fetchMock).not.toHaveBeenCalled();

    await userEvent.type(screen.getByLabelText(/Message on the lock screen/), "Please return to the front desk");
    await submit();
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    expect(sentBody(fetchMock)).toEqual({ type: "lost_mode_on", payload: { message: "Please return to the front desk", footnote: "Asset 0001" } });
  });

  it("needs nothing on Android, where a standard message is shown", async () => {
    const fetchMock = stubSend();
    open("lost_mode_on", [{ id: "d2", name: "pixel-cart-1", platform: "android" }]);
    expect(screen.getByRole("dialog")).toHaveTextContent("Leave empty to show a standard message");
    await submit();
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    expect(sentBody(fetchMock)).toEqual({ type: "lost_mode_on", payload: {} });
  });
});

describe("Install an app", () => {
  const submit = () => userEvent.click(screen.getByRole("button", { name: "Install an app" }));
  const mac = [{ id: "d1", name: "studio-mac", platform: "macos" }] as const;

  it("says it is for Apple MDM only and names no installer formats other channels would need", () => {
    open("install_app", [...mac]);
    const dialog = screen.getByRole("dialog");
    expect(dialog).toHaveTextContent("Only devices managed with Apple MDM accept this command");
    expect(dialog).not.toHaveTextContent(/winget|msi|apk|deb|rpm/);
  });

  it("sends an App Store ID as a number and refuses anything else", async () => {
    const fetchMock = stubSend();
    open("install_app", [...mac]);
    await userEvent.type(screen.getByLabelText("App Store ID"), "id12");
    await submit();
    expect(screen.getByRole("dialog")).toHaveTextContent("Enter the App Store ID as a number");
    expect(fetchMock).not.toHaveBeenCalled();
    await userEvent.clear(screen.getByLabelText("App Store ID"));
    await userEvent.type(screen.getByLabelText("App Store ID"), "1234567890");
    await submit();
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    expect(sentBody(fetchMock)).toEqual({ type: "install_app", payload: { itunes_store_id: 1234567890 } });
  });

  it("sends a bundle identifier on its own", async () => {
    const fetchMock = stubSend();
    open("install_app", [...mac]);
    await userEvent.click(screen.getByLabelText("By bundle identifier"));
    await submit();
    expect(screen.getByRole("dialog")).toHaveTextContent("Enter the bundle identifier.");
    await userEvent.type(screen.getByRole("textbox", { name: "Bundle identifier" }), "test.example.notes");
    await submit();
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    expect(sentBody(fetchMock)).toEqual({ type: "install_app", payload: { id: "test.example.notes" } });
  });

  it("takes only an https app manifest address", async () => {
    const fetchMock = stubSend();
    open("install_app", [...mac]);
    await userEvent.click(screen.getByLabelText("From an app manifest"));
    expect(screen.getByRole("dialog")).toHaveTextContent("The address of the installer itself does not work.");
    const box = screen.getByRole("textbox", { name: "Manifest address" });
    await userEvent.type(box, "http://files.example.test/notes/manifest.plist");
    await submit();
    expect(screen.getByRole("dialog")).toHaveTextContent("Enter the https address of the app manifest.");
    expect(fetchMock).not.toHaveBeenCalled();
    await userEvent.clear(box);
    await userEvent.type(box, "https://files.example.test/notes/manifest.plist");
    await submit();
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    expect(sentBody(fetchMock)).toEqual({ type: "install_app", payload: { url: "https://files.example.test/notes/manifest.plist" } });
  });
});

describe("fields the server hides", () => {
  it("shows a hidden secret as muted words, never as a value", () => {
    render(<Fields data={{ pin: "(hidden)", message: "Return to the front desk", attempts: 3, nested: { a: 1 }, output: "x" }} skip={["output"]} />);
    expect(screen.getByText("Pin").nextElementSibling).toHaveTextContent(/^Hidden$/);
    expect(screen.queryByText("(hidden)")).toBeNull();
    expect(screen.getByText("Message").nextElementSibling).toHaveTextContent("Return to the front desk");
    expect(screen.getByText("Attempts").nextElementSibling).toHaveTextContent("3");
    expect(screen.queryByText("Nested")).toBeNull();
    expect(screen.queryByText("Output")).toBeNull();
  });
});
