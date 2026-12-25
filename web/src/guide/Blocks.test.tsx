import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Block, Field, GuideForm as FormDef, Step } from "../api/types";
import { Blocks, hasWait } from "./Blocks";
import { buildBody, validate } from "./GuideForm";
import { GuideView, guideIsWaiting, guideProgress } from "./GuideView";
import { fixtureGuide, fixtureGuideDone } from "./fixture";

const steps = fixtureGuide.steps as Step[];
const step = (id: string) => steps.find((s) => s.id === id) as Step;
const allBlocks = steps.flatMap((s) => s.blocks ?? []) as Block[];
const formDef = allBlocks.find((b) => b.kind === "form")?.form as FormDef;
const fields = formDef.fields as Field[];

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("the fixture guide", () => {
  it("covers every block kind and every field type, so these tests cover them too", () => {
    expect([...new Set(allBlocks.map((b) => b.kind))].sort()).toEqual(["copy", "download", "form", "link", "note", "qr", "status", "text", "wait"]);
    expect([...new Set(fields.map((f) => f.type))].sort()).toEqual(["checkbox", "email", "file", "number", "password", "select", "text", "textarea", "url"]);
  });
});

describe("block renderer", () => {
  it("text: renders markdown as paragraphs, lists, bold, code and safe links", () => {
    render(<Blocks blocks={step("read").blocks} />);
    expect(screen.getByText("bold text").tagName).toBe("STRONG");
    expect(screen.getByText("inline code").tagName).toBe("CODE");
    const link = screen.getByRole("link", { name: /link to the docs/ });
    expect(link).toHaveAttribute("href", "https://docs.example.test/setup");
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveAttribute("rel", expect.stringContaining("noopener"));
    expect(screen.getByText("First point").closest("ul")).not.toBeNull();
    expect(screen.getByText("Numbered two").closest("ol")).not.toBeNull();
  });

  it("text: never turns a javascript: link into a link, and renders italics", () => {
    render(<Blocks blocks={[{ kind: "text", text: "A [bad link](javascript:alert(1)) and an *important* word." }]} />);
    expect(screen.queryByRole("link")).toBeNull();
    expect(screen.getByText("important").tagName).toBe("EM");
  });

  it("note: one per tone, with relative links kept in the console", () => {
    const { container } = render(<Blocks blocks={step("read").blocks} />);
    expect(container.querySelectorAll(".note").length).toBe(3);
    expect(container.querySelector(".note--warning")).toHaveTextContent("expires after one year");
    expect(container.querySelector(".note--success")).toHaveTextContent("A success note.");
    const rel = screen.getByRole("link", { name: "relative link" });
    expect(rel).toHaveAttribute("href", "/settings");
    expect(rel).not.toHaveAttribute("target");
  });

  it("status: says OK, not yet or unknown in words, not only by colour", () => {
    render(<Blocks blocks={step("read").blocks} />);
    expect(screen.getByText("Server address is set").closest("p")).toHaveTextContent("OK: Server address is set");
    expect(screen.getByText("Push certificate uploaded").closest("p")).toHaveTextContent("Not yet: Push certificate uploaded");
    expect(screen.getByText("Vendor reachable").closest("p")).toHaveTextContent("Unknown: Vendor reachable");
    expect(screen.getByText("Nothing uploaded yet.")).toBeInTheDocument();
  });

  it("link: an external link opens in a new tab and says so", () => {
    render(<Blocks blocks={step("fetch").blocks} />);
    const link = screen.getByRole("link", { name: /Open the vendor portal/ });
    expect(link).toHaveAttribute("href", "https://portal.example.test/certificates");
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveTextContent("opens in a new tab");
  });

  it("copy: shows the whole value and copies it", async () => {
    const writeText = vi.fn(async () => undefined);
    Object.defineProperty(window, "isSecureContext", { value: true, configurable: true });
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    render(<Blocks blocks={[{ kind: "copy", label: "Server address", value: "https://mdm.example.test" }]} />);
    expect(screen.getByText("https://mdm.example.test")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Copy" }));
    expect(writeText).toHaveBeenCalledWith("https://mdm.example.test");
    expect(await screen.findByText("Copied")).toBeInTheDocument();
  });

  it("download: fetches with the session and saves under the given filename", async () => {
    const fetchMock = vi.fn(async () => new Response("request-bytes", { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);
    const createObjectURL = vi.fn(() => "blob:fake");
    Object.assign(URL, { createObjectURL, revokeObjectURL: vi.fn() });
    let saved = "";
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
      saved = this.download;
    });
    render(<Blocks blocks={step("fetch").blocks} />);
    expect(screen.getByText("forest-request.csr")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Download signing request" }));
    await waitFor(() => expect(click).toHaveBeenCalled());
    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe("/api/v1/example/request.csr");
    expect(init.credentials).toBe("same-origin");
    expect(saved).toBe("forest-request.csr");
    click.mockRestore();
  });

  it("download: shows the server's message when it fails", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => new Response(JSON.stringify({ error: { code: "conflict", message: "upload the push certificate first" } }), { status: 409, headers: { "Content-Type": "application/json" } })),
    );
    render(<Blocks blocks={[{ kind: "download", label: "Download profile", url: "/api/v1/example/profile" }]} />);
    await userEvent.click(screen.getByRole("button", { name: "Download profile" }));
    expect(await screen.findByText("upload the push certificate first")).toBeInTheDocument();
  });

  it("qr: draws the code locally as an image with a label, and falls back to copy when it is too long", () => {
    const { container, rerender } = render(<Blocks blocks={step("fetch").blocks} />);
    const qr = screen.getByRole("img", { name: "QR code: Scan with the device camera" });
    expect(qr.tagName.toLowerCase()).toBe("svg");
    expect(container.querySelector("img")).toBeNull();
    rerender(<Blocks blocks={[{ kind: "qr", label: "Huge", value: "x".repeat(8000) }]} />);
    expect(screen.queryByRole("img")).toBeNull();
    expect(screen.getByText(/too long for a QR code/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Copy" })).toBeInTheDocument();
  });

  it("wait: shows that it is waiting, then celebrates once the step is done", () => {
    const blocks = step("wait").blocks;
    const { rerender } = render(<Blocks blocks={blocks} />);
    expect(screen.getByRole("status")).toHaveTextContent("Waiting for the first device");
    rerender(<Blocks blocks={blocks} ctx={{ stepDone: true }} />);
    expect(screen.getByRole("status")).toHaveTextContent("Done");
    expect(hasWait(blocks)).toBe(true);
    expect(hasWait(step("read").blocks)).toBe(false);
  });

  it("a block kind this console does not know still shows its text or value", () => {
    render(
      <Blocks
        blocks={[
          { kind: "hologram", text: "Shown as plain text." },
          { kind: "hologram", label: "A value", value: "abc-123" },
          { kind: "hologram" },
        ]}
      />,
    );
    expect(screen.getByText("Shown as plain text.")).toBeInTheDocument();
    expect(screen.getByText("abc-123")).toBeInTheDocument();
  });
});

describe("guide forms", () => {
  const renderForm = (ctx = {}) => render(<Blocks blocks={step("configure").blocks} ctx={ctx} />);

  it("renders every field type with its label, help, default and the right control", () => {
    renderForm();
    expect(screen.getByLabelText("Display name")).toHaveAttribute("type", "text");
    expect(screen.getByLabelText("Display name")).toHaveAttribute("placeholder", "Example Org");
    expect(screen.getByText("Shown on the device during enrollment.")).toBeInTheDocument();
    expect(screen.getByLabelText(/Contact email/)).toHaveAttribute("type", "email");
    expect(screen.getByLabelText(/Portal address/)).toHaveAttribute("type", "url");
    expect(screen.getByLabelText(/Portal address/)).toHaveValue("https://portal.example.test");
    expect(screen.getByLabelText("Shared secret")).toHaveAttribute("type", "password");
    expect(screen.getByLabelText(/^Port( |$)/)).toHaveAttribute("type", "number");
    expect(screen.getByLabelText(/^Port( |$)/)).toHaveValue(8443);
    expect(screen.getByLabelText(/Notes/).tagName).toBe("TEXTAREA");
    expect(screen.getByLabelText("Renew automatically")).toBeChecked();
    expect(screen.getByLabelText(/Mode/)).toHaveValue("supervised");
    expect(within(screen.getByLabelText(/Mode/)).getByRole("option", { name: "Personal devices" })).toBeInTheDocument();
    expect(screen.getByLabelText("Certificate")).toHaveAttribute("type", "file");
    expect(screen.getByLabelText("Certificate")).toHaveAttribute("accept", ".pem,.cer");
    expect(screen.getByLabelText(/Private key/)).toHaveAttribute("type", "file");
    expect(screen.getByRole("button", { name: "Save details" })).toBeInTheDocument();
  });

  it("asks for required fields before sending anything", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    renderForm();
    await userEvent.click(screen.getByRole("button", { name: "Save details" }));
    expect(screen.getAllByText("Fill this in.").length).toBe(2);
    expect(screen.getByText("Choose a file.")).toBeInTheDocument();
    expect(screen.getByLabelText("Display name")).toHaveAttribute("aria-invalid", "true");
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("posts JSON to the block's method and path, files as text or base64, then reloads", async () => {
    const fetchMock = vi.fn(async () => new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", fetchMock);
    const onChanged = vi.fn();
    renderForm({ onChanged });
    await userEvent.type(screen.getByLabelText("Display name"), "Example Org");
    await userEvent.type(screen.getByLabelText("Shared secret"), "s3cret");
    await userEvent.clear(screen.getByLabelText(/^Port( |$)/));
    await userEvent.type(screen.getByLabelText(/^Port( |$)/), "9443");
    await userEvent.click(screen.getByLabelText("Renew automatically"));
    await userEvent.selectOptions(screen.getByLabelText(/Mode/), "byod");
    await userEvent.upload(screen.getByLabelText("Certificate"), new File(["-----BEGIN CERTIFICATE-----\nabc\n"], "example.pem", { type: "application/x-pem-file" }));
    await userEvent.upload(screen.getByLabelText(/Private key/), new File([new Uint8Array([0, 1, 2, 250, 255])], "example.p8"));
    await userEvent.click(screen.getByRole("button", { name: "Save details" }));

    await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(1));
    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe("/api/v1/example/configure");
    expect(init.method).toBe("POST");
    expect(new Headers(init.headers).get("X-Forest-Request")).toBe("1");
    expect(JSON.parse(init.body as string)).toEqual({
      display_name: "Example Org",
      portal_url: "https://portal.example.test",
      secret: "s3cret",
      port: 9443,
      auto_renew: false,
      mode: "byod",
      certificate: "-----BEGIN CERTIFICATE-----\nabc\n",
      key: "AAEC+v8=",
    });
    expect(await screen.findByText("Saved")).toBeInTheDocument();
  });

  it("puts the server's field errors on the matching inputs and shows its message for the rest", async () => {
    const fill = async () => {
      await userEvent.type(screen.getByLabelText("Display name"), "Example Org");
      await userEvent.type(screen.getByLabelText("Shared secret"), "s3cret");
      await userEvent.upload(screen.getByLabelText("Certificate"), new File(["x"], "example.pem"));
    };
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => new Response(JSON.stringify({ error: { code: "invalid", message: "check the form", fields: { secret: "the shared secret is too short" } } }), { status: 422, headers: { "Content-Type": "application/json" } })),
    );
    const onChanged = vi.fn();
    const { unmount } = renderForm({ onChanged });
    await fill();
    await userEvent.click(screen.getByRole("button", { name: "Save details" }));
    expect(await screen.findByText("the shared secret is too short")).toBeInTheDocument();
    expect(screen.getByLabelText("Shared secret")).toHaveAttribute("aria-invalid", "true");
    expect(screen.queryByText("check the form")).toBeNull();
    expect(onChanged).not.toHaveBeenCalled();
    unmount();

    vi.stubGlobal(
      "fetch",
      vi.fn(async () => new Response(JSON.stringify({ error: { code: "conflict", message: "the vendor rejected this certificate" } }), { status: 409, headers: { "Content-Type": "application/json" } })),
    );
    renderForm();
    await fill();
    await userEvent.click(screen.getByRole("button", { name: "Save details" }));
    expect(await screen.findByText("the vendor rejected this certificate")).toBeInTheDocument();
  });

  it("does not submit when the role is not allowed, and says why", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    renderForm({ blocked: "Only administrators can change setup" });
    const button = screen.getByRole("button", { name: /Save details/ });
    expect(button).toHaveAttribute("aria-disabled", "true");
    expect(screen.getByRole("tooltip")).toHaveTextContent("Only administrators can change setup");
    await userEvent.click(button);
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("buildBody and validate handle each field type", async () => {
    const f = (type: string, extra: Partial<Field> = {}): Field => ({ name: type, label: type, type, ...extra }) as Field;
    const body = await buildBody(
      [f("text"), f("email", { default: "a@example.test" }), f("number"), f("checkbox"), f("select"), f("textarea", { required: true }), f("file")],
      { text: "", email: "", number: "12.5", checkbox: true, select: "b", textarea: "", file: null },
    );
    // Untouched optional text is left out; a cleared default and a required field are sent; no file means no key.
    expect(body).toEqual({ email: "", number: 12.5, checkbox: true, select: "b", textarea: "" });
    expect(validate([f("number"), f("text", { required: true }), f("checkbox", { required: true })], { number: "abc", text: " ", checkbox: false })).toEqual({ number: "Enter a number.", text: "Fill this in." });
  });
});

describe("guide view", () => {
  it("shows the steps as an ordered trail with their state in words and opens the next one", () => {
    render(<GuideView guide={fixtureGuide} />);
    const list = screen.getByRole("list", { name: "Steps: Example channel" });
    const items = within(list).getAllByRole("button", { expanded: false }).concat(within(list).getAllByRole("button", { expanded: true }));
    expect(items.length).toBeGreaterThanOrEqual(5);
    expect(screen.getByRole("button", { name: /Read the introduction.*Done/ })).toHaveAttribute("aria-expanded", "false");
    expect(screen.getByRole("button", { name: /Enter the details.*Next/ })).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("button", { name: /Add a second certificate.*Optional/ })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Enroll a test device.*Later/ })).toBeInTheDocument();
    expect(screen.getByLabelText("Display name")).toBeInTheDocument();
  });

  it("opens any step on request", async () => {
    render(<GuideView guide={fixtureGuide} />);
    await userEvent.click(screen.getByRole("button", { name: /Get the request file/ }));
    expect(screen.getByRole("button", { name: "Download signing request" })).toBeInTheDocument();
    expect(screen.queryByLabelText("Display name")).toBeNull();
  });

  it("counts required steps only and knows when to keep polling", () => {
    expect(guideProgress(fixtureGuide)).toEqual({ done: 2, total: 4 });
    expect(guideProgress(fixtureGuideDone)).toEqual({ done: 4, total: 4 });
    expect(guideIsWaiting(fixtureGuide)).toBe(true);
    expect(guideIsWaiting(fixtureGuideDone)).toBe(false);
  });

  it("moves on when a step becomes done", () => {
    const { rerender } = render(<GuideView guide={fixtureGuide} />);
    const next = { ...fixtureGuide, steps: steps.map((s) => (s.id === "configure" ? { ...s, state: "done" } : s.id === "wait" ? { ...s, state: "current" } : s)) };
    rerender(<GuideView guide={next} />);
    expect(screen.getByRole("button", { name: /Enroll a test device.*Next/ })).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("status")).toHaveTextContent("Waiting for the first device");
  });
});
