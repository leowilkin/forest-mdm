// A guide that uses every block kind and every field type. It backs the
// renderer's unit tests and the development-only preview at /dev/guide, so a
// channel author can see how any block will look before wiring it up.
import type { EnrollmentMethod, Guide } from "../api/types";

export const fixtureGuide: Guide = {
  id: "fixture",
  title: "Example channel",
  summary: "Every kind of block a guide can contain, in one place.",
  platforms: ["macos", "ios", "android"],
  state: "in_progress",
  steps: [
    {
      id: "read",
      title: "Read the introduction",
      state: "done",
      blocks: [
        {
          kind: "text",
          text: "This step shows **bold text**, `inline code` and a [link to the docs](https://docs.example.test/setup).\n\nA second paragraph, then a list:\n\n- First point\n- Second point with `code`\n\n1. Numbered one\n2. Numbered two",
        },
        { kind: "note", tone: "info", text: "An informational note with a [relative link](/settings)." },
        { kind: "note", tone: "warning", text: "A warning: the certificate **expires after one year**." },
        { kind: "note", tone: "success", text: "A success note." },
        { kind: "status", label: "Server address is set", ok: true, text: "https://mdm.example.test" },
        { kind: "status", label: "Push certificate uploaded", ok: false, text: "Nothing uploaded yet." },
        { kind: "status", label: "Vendor reachable" },
      ],
    },
    {
      id: "fetch",
      title: "Get the request file",
      state: "done",
      blocks: [
        { kind: "text", text: "Download the signing request, then open the vendor portal." },
        { kind: "download", label: "Download signing request", url: "/api/v1/example/request.csr", filename: "forest-request.csr" },
        { kind: "link", label: "Open the vendor portal", url: "https://portal.example.test/certificates" },
        { kind: "copy", label: "Server address", value: "https://mdm.example.test" },
        {
          kind: "copy",
          label: "Install command",
          value: "curl -fsSL https://mdm.example.test/agent/install.sh | sudo sh -s -- EXAMPLE-TOKEN-0001",
        },
        { kind: "qr", label: "Scan with the device camera", value: "https://mdm.example.test/enroll/EXAMPLE-TOKEN-0001" },
      ],
    },
    {
      id: "configure",
      title: "Enter the details",
      state: "current",
      blocks: [
        { kind: "text", text: "Fill in the form. Every field type appears once." },
        {
          kind: "form",
          form: {
            operation: "example.configure",
            method: "POST",
            path: "/api/v1/example/configure",
            submit: "Save details",
            fields: [
              { name: "display_name", label: "Display name", type: "text", required: true, placeholder: "Example Org", help: "Shown on the device during enrollment." },
              { name: "contact", label: "Contact email", type: "email", placeholder: "it@example.test" },
              { name: "portal_url", label: "Portal address", type: "url", default: "https://portal.example.test" },
              { name: "secret", label: "Shared secret", type: "password", required: true },
              { name: "port", label: "Port", type: "number", default: "8443" },
              { name: "notes", label: "Notes", type: "textarea", help: "Anything the next administrator should know." },
              { name: "auto_renew", label: "Renew automatically", type: "checkbox", default: "true", help: "Uses `auto_renew` in the operation input." },
              {
                name: "mode",
                label: "Mode",
                type: "select",
                default: "supervised",
                options: [
                  { value: "byod", label: "Personal devices" },
                  { value: "supervised", label: "Company devices" },
                ],
              },
              { name: "certificate", label: "Certificate", type: "file", required: true, accept: ".pem,.cer", help: "The `.pem` file from the vendor portal." },
              { name: "key", label: "Private key", type: "file", accept: ".p8,.p12", encoding: "base64" },
            ],
          },
        },
      ],
    },
    {
      id: "optional",
      title: "Add a second certificate",
      state: "current",
      optional: true,
      blocks: [{ kind: "text", text: "Only needed if you manage two organizations." }],
    },
    {
      id: "wait",
      title: "Enroll a test device",
      state: "todo",
      blocks: [
        { kind: "text", text: "Open the enrollment link on a device." },
        { kind: "wait", label: "Waiting for the first device" },
      ],
    },
  ],
};

/** The same guide with everything finished, to see the completed state. */
export const fixtureGuideDone: Guide = {
  ...fixtureGuide,
  id: "fixture-done",
  title: "Example channel (finished)",
  state: "ready",
  steps: (fixtureGuide.steps ?? []).map((s) => ({ ...s, state: "done" })),
};

export const fixtureMethods: EnrollmentMethod[] = [
  {
    id: "example-phone",
    channel: "example",
    platforms: ["ios", "ipados"],
    title: "Install the management profile",
    summary: "Takes about a minute.",
    blocks: [
      { kind: "text", text: "Tap the button, then open **Settings** and tap **Profile Downloaded**." },
      { kind: "download", label: "Download profile", url: "/api/v1/example/profile", filename: "forest.mobileconfig" },
    ],
  },
  {
    id: "example-android",
    channel: "example",
    platforms: ["android"],
    title: "Scan the setup code",
    blocks: [
      { kind: "text", text: "On a new or reset phone, tap the welcome screen six times and scan this code." },
      { kind: "qr", label: "Setup code", value: "https://mdm.example.test/enroll/EXAMPLE-TOKEN-0001" },
    ],
  },
  {
    id: "example-computer",
    channel: "example",
    platforms: ["macos", "linux"],
    title: "Install the Forest agent",
    summary: "Run one command in a terminal.",
    blocks: [{ kind: "copy", label: "Install command", value: "curl -fsSL https://mdm.example.test/agent/install.sh | sudo sh -s -- EXAMPLE-TOKEN-0001" }],
  },
];
