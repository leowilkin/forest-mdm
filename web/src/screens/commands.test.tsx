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
    open("wipe", [{ id: "d2", name: "pixel-personal", platform: "android", facts: { supervised: false } }]);
    expect(screen.getByRole("dialog")).toHaveTextContent("Personal apps and data are not touched; Forest cannot erase the whole phone.");
    expect(screen.getByRole("button", { name: /Remove the work profile/ })).toHaveAttribute("aria-disabled", "true");
  });

  it("unenrolling a fully managed Android device warns that it erases, asks for the name, and sends erase", async () => {
    const fetchMock = stubSend();
    open("unenroll", [{ id: "d3", name: "kiosk-lobby", platform: "android", facts: { supervised: true } }]);
    expect(screen.getByRole("dialog")).toHaveTextContent("unenrolling it factory-resets it");
    expect(screen.getByRole("button", { name: /Unenroll and erase/ })).toHaveAttribute("aria-disabled", "true");
    await userEvent.type(screen.getByLabelText("Type the device name (kiosk-lobby) to confirm"), "kiosk-lobby");
    await userEvent.click(screen.getByRole("button", { name: /Unenroll and erase/ }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    const [, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
    expect(JSON.parse(init.body as string)).toEqual({ type: "unenroll", payload: { erase: true } });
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
