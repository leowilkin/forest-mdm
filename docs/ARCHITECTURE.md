# Architecture

Forest is one Go binary that serves a web console, a REST API, an MCP endpoint
and the device protocols for every platform. It stores everything in SQLite
(single container) or PostgreSQL (several replicas).

It borrows one idea from each of its inspirations and tries to keep each small:

- **OMDM**: one `docker compose up`, a setup code in the log, native MDM
  protocols for Apple and Windows with no cloud in between, and honesty about
  what a platform does not allow.
- **Fleet**: an agent for computers, inventory as data, policies you can check
  devices against, an API for everything.
- **Headwind MDM**: scan-a-QR-code Android enrollment, configurations and kiosk
  mode, app deployment.

## Layout

```
cmd/forest/            server entrypoint (serve, healthcheck, version)
cmd/forest-agent/      agent entrypoint
internal/core/         domain types: Device, Facts, Policy, PolicySpec, Command ... no I/O
internal/store/        SQL persistence (SQLite + PostgreSQL), migrations
internal/op/           operation registry: one definition -> REST + OpenAPI + MCP
internal/app/          the core: enrollment, inventory, commands, policy assignment,
                       compliance, auth, settings, setup guides, the Channel interface
internal/api/          HTTP server: REST binding, OpenAPI, MCP, core operations, tests
internal/channel/      one package per channel: agent, apple, windows, android
internal/agentd/       the agent program itself (collectors, executor, service install);
                       docs/platforms/agent.md describes what it does and its protocol
android/               app/: the Forest agent for Android, a device-owner app speaking
                       the agent protocol (docs/platforms/android-agent.md); Kotlin, no dependencies.
                       companion/: the companion app that installs library APKs on
                       Android Enterprise devices through Google's AMAPI SDK
internal/webui/        embeds the built console (web/ -> internal/webui/dist)
web/                   the console (React + TypeScript + Vite)
deploy/                compose files, Helm chart, plain Kubernetes manifest
Dockerfile             the container image (console, agents and server in one build)
docs/                  user and contributor documentation
```

Dependencies point one way: `core` ← `store` ← `app` ← `channel/*`, `api`.
`op` depends only on `core`. Channels never import `api` or each other.

## One model for every platform

A **device** is one machine. It is connected through one or more **channels**
(`agent`, `apple`, `windows`, `android`); a Mac with Apple MDM and the agent is
still one device.

Forest never merges two records on its own. A serial number or hardware UUID
is something the device says about itself, so a new enrollment always gets its
own record. `devices.get` lists other records that report the same hardware
(`same_hardware`) and an administrator joins them with `devices.merge`, which
only accepts two records of the same platform that do not share a channel.
To connect a second channel without a detour through two records, an
administrator creates an enrollment link for that device
(`enrollment_tokens.create` with `device_id`). It works once, expires, and
whatever enrolls with it becomes another channel of that device.

A device is assigned to at most one **person** (`devices.update` with
`person_id`). People are who devices belong to, not console users: they never
sign in. A **team** is a set of people, and a device belongs to the teams of
its person. A shared device nobody owns (a lab tablet) can also be put on one
team directly (`team_id`); its `team_ids` are that team plus its person's.
Teams do not carry policies themselves: a dynamic group whose rule
has `team_ids` (or `person_ids`) collects the devices, and policies are
assigned to that group as usual, so a person joining or leaving a team moves
their devices in or out of the policy. Before people existed the owner was a
free-text `assigned_user` label. On the first start with people, labels that
are plain email addresses became people; the rest stay on their devices until
an administrator gives them to a person or a team
(`people.unmatched_labels`, `people.assign_label`). Forest does not guess who a label like "front desk"
means.

Everything an admin does is expressed once, platform-neutrally, and each
channel translates:

| Concept | Type | Channels turn it into |
|---|---|---|
| Inventory | `core.Facts` | each channel fills the fields it can see |
| Policy | `core.PolicySpec` | configuration profiles / DDM, CSP SyncML, Android policy JSON, agent checks |
| Command | `core.Command` (`lock`, `wipe`, `run_script` ...) | MDM commands, SyncML Exec, AMAPI commands, agent actions |
| Library app | `core.App` / `core.AppVersion` | `InstallApplication` with a manifest (iOS), `InstallEnterpriseApplication` (signed Mac packages), the agents' own installers (Android, macOS), AMAPI custom apps; see docs/manage/apps.md |
| Setup | `app.Guide` | steps and blocks rendered as a wizard |
| Enrollment | `app.EnrollmentMethod` | profile download, QR code, install command |

Channels declare what they support in `ChannelInfo.Commands` and
`ChannelInfo.Settings` per platform. The core uses that to pick a channel for a
command, to hand a channel only the policy settings it can enforce, and to mark
the rest `unsupported` instead of failing. The console shows the same matrix
(`GET /api/v1/capabilities`). Be honest in these lists: list a setting only if
the channel really enforces or verifies it on that platform.

## Operations: write once, served three ways

Every server capability is registered once with `op.Register`:

```go
type renameIn struct {
    ID   string `json:"id" path:"id"`
    Name string `json:"name" jsonschema:"the new display name"`
}
op.Register(r, op.Meta{ID: "devices.rename", Method: "POST", Path: "/devices/{id}/rename",
    Tag: "devices", Role: op.Operator, Summary: "Rename a device"},
    func(ctx context.Context, in renameIn) (*core.Device, error) { ... })
```

From that one definition Forest serves `POST /api/v1/devices/{id}/rename`, an
entry in `/api/v1/openapi.json`, and the MCP tool `devices_rename` at `/mcp`.
A test asserts every operation is an MCP tool, so the API and MCP cannot drift.

Rules:

- The input is a flat struct. Fields tagged `path:"x"` or `query:"x"` come from
  the URL over REST; the rest is the JSON body. Over MCP all fields are tool
  arguments. Every field needs a `json` tag; use `jsonschema:"..."` for the
  description people and models will read.
- A file upload is one input field of type `*op.Upload` tagged `json:"-"`.
  Over REST the raw request body is streamed into it and the other fields
  come from the path and query string. Over MCP it is nil, so the operation
  must also take another way in (`apps.upload` takes a `source_url`).
- Outputs are structs (use `op.Page[T]` for lists, `op.Empty` for nothing,
  `*op.File` for downloads). Never return a nil slice: use `[]T{}`.
- Return `*op.Error` for anything the caller can fix (`op.NotFound`,
  `op.Invalid(field, ...)`, `op.Conflict`, `op.Unavailable`). Returning
  `store.ErrNotFound` is turned into a 404. Anything else is a logged 500.
- `Role` is the minimum role (`op.Public`, `Viewer`, `Operator`, `Admin`).
  Mark irreversible operations `Destructive`. Use `NoMCP` only for
  browser-session operations.
- Every non-GET operation is written to the audit log automatically.
- Write `Summary` and `Description` for a person who has never seen Forest:
  they are the API reference and the tool descriptions.

## Channels

A channel implements `app.Channel` (see `internal/app/channel.go`) and talks to
the core only through `*app.App`:

| Call | When |
|---|---|
| `a.Enroll(ctx, app.EnrollRequest{...})` | a device joins; returns the device. A channel + external id that is already linked is refused with 409 unless `Reenroll` is set |
| `a.UpdateFacts(ctx, deviceID, channel, facts)` | fresh inventory; merges non-empty fields |
| `a.Store.ReplaceSoftware(ctx, deviceID, list)` | fresh software inventory |
| `a.Seen(ctx, deviceID, channel)` | the device checked in |
| `a.ClaimCommands(ctx, deviceID, channel, max)` | take queued commands (marks them sent) |
| `a.FinishCommand(ctx, id, status, result, errText)` | a command finished |
| `a.DesiredPolicies(ctx, deviceID, channel)` | the policies to enforce now, with the supported setting keys. Each spec is cut down to the settings the channel declares in `Info().Settings` for that platform, so declare every setting you translate or you will not receive it |
| `a.ReportPolicy(ctx, deviceID, policyID, channel, version, status, detail)` | applied or failed |
| `a.Unenrolled(ctx, channel, externalID)` | the device left this channel |
| `a.Setting / a.SetSetting(ctx, key, value, secret)` | channel configuration; `secret` encrypts at rest |
| `a.Store.KVGet/KVSet/KVDelete/KVKeys(ctx, bucket, key)` | channel-private state (protocol state, certificates) |
| `a.DesiredApps(ctx, deviceID, channel)` | the library apps (and versions) the device's policies give it |
| `a.ReportAppInstall(ctx, deviceID, appID, versionID, status, detail)` | installing, installed or failed |
| `a.AppDownloadURL(ctx, version)` | where a device downloads a library file |
| `a.PublicURL(ctx)`, `a.OrgName(ctx)` | instance facts |

Set `EnrollRequest.Reenroll` only after the channel has proved the caller is
the device that holds the existing link: the agent's previous secret, the
client certificate issued at the first enrollment, a signed check-in. An
enrollment token alone proves nothing about which device is asking; it is
shared by everyone who was given the link.

The core calls the channel's `Notify(ctx, device, link)` whenever the device has
queued commands or its desired policies changed. Push-capable channels send a
push; the agent's long poll is woken by the core already; cloud-API channels do
the work inside `Notify`.

A command expires seven days after it was created. Once a minute the core
(`App.Maintain`) marks expired commands as `expired`, both the ones no device
picked up and the ones a device took and never answered, with a sentence saying
which. A device that answers after that still gets its result recorded.

Conventions:

- The channel ID prefixes everything the channel owns: operation IDs
  (`apple.push_cert.upload`), setting keys (`apple.push_topic`), kv buckets
  (`apple.…`), URL paths (`/mdm/apple/...`, except where a protocol fixes the path).
- Channels compute everything fresh from the database: no in-memory state that
  another replica would not have. Background loops must be safe to run on
  every replica at once.
- Private keys and tokens are stored with `SetSetting(..., secret=true)` or
  encrypted with `a.Encrypt` before going into kv. Never return them from an
  operation, never log them.
- `Guide()` returns live state: a step is `done` only when the thing it asks
  for is verifiably configured. Guides must take someone who has never done
  this from zero to an enrolled device, including the parts that happen on
  other people's websites.

## Setup guides

`app.Guide` → `Step` → `Block` (see `internal/app/guide.go`). Blocks are the
whole vocabulary the console needs: `text`, `note`, `link`, `copy`, `download`,
`qr`, `form`, `status`, `wait`. A `form` names an operation and its fields; the
console posts the fields as that operation's JSON input and reloads the guide.
Because guides are data, the console needs no channel-specific screens and MCP
clients can walk a person through setup with `setup_guides`.

## Storage rules

SQL must run unchanged on SQLite and PostgreSQL:

- `?` placeholders (rebound for PostgreSQL), `TEXT` ids, `BIGINT` unix
  milliseconds for time (`core.Time` handles it), JSON as `TEXT`, `BOOLEAN`,
  `BLOB` (rewritten to `BYTEA`).
- Upserts use `ON CONFLICT (...) DO UPDATE SET x = excluded.x`.
- No dialect functions, no `RETURNING *` tricks, no implicit type coercion.
- Finish reading a result set before issuing another query (use `collect`).
- Schema changes are new files in `internal/store/migrations/`, never edits.
- Large files (app uploads) go in `blobs` / `blob_chunks`, 4 MB a row, written
  one statement per chunk (`Store.WriteBlob`) and read through `Store.OpenBlob`.

Run the suite on PostgreSQL with `FOREST_TEST_DATABASE_URL=postgres://...`.
In each test harness, use `testdb.URL(t)` from `forestmdm/internal/testdb`.
It returns a temporary SQLite file or creates a private PostgreSQL schema
and drops it at cleanup. Reuse the returned URL when several connections
should share data. Register store cleanup after calling the helper so the
connections close before the schema is dropped.

## Security model

- The registry checks roles and the server authorization hook before calling
  handlers on either transport. See [security](self-hosting/security.md).
  A password creates a restricted session until required factors are verified.
  Encrypted factor data is per user. Challenges and approvals are per session.
  A per-user database lock serializes one-time code and approval consumption.
- Tokens need explicit operation scopes for writes in addition to role checks.

- People sign in with email and password (argon2id) and get an HttpOnly session
  cookie; state-changing cookie requests must carry `X-Forest-Request`.
- API and MCP clients use bearer tokens (`fst_...`), stored hashed, with a role.
- The first administrator can only be created with the setup code from the log
  (80 random bits unless `FOREST_SETUP_CODE` is set; wrong guesses are limited
  per address). With several replicas set `FOREST_SETUP_CODE`, because each
  replica would otherwise print its own.
- A device has at most one link per channel, and a channel id links to one
  device; both are database keys, and enrollment is one transaction, so racing
  enrollments cannot both win.
- A device is sent only the policy sections its channel enforces.
- Command payloads and results are sealed at rest like policy specs. On read,
  secret-looking payload fields (a new passcode) are hidden from everyone, a
  payload is shown only to roles that could send that command type, and the
  output of scripts and native commands is shown to operators and up. Saved
  scripts are readable by operators and up; script text inside policies by
  administrators only. A channel that has delivered a secret may drop it with
  `a.Store.SetCommandPayload`.
- The secret of an enrollment link made for one device is shown to
  administrators only.
- Devices authenticate per channel (agent secret, MDM client certificate ...).
  Device-facing endpoints never accept console credentials and vice versa.
- Secrets at rest are sealed with the instance key (`FOREST_SECRET_KEY`).
  Policy specs are sealed whole, because they carry Wi-Fi passwords and custom
  payloads.
- Reading a policy never returns a Wi-Fi password: the network comes back with
  `password_set: true`, and saving it with an empty password keeps the stored
  one. Custom payloads are returned to administrators only; everyone else gets
  `custom: {"redacted": true}`.
- Commands that run code or cannot be undone (`run_script`, `raw`,
  `install_app`, `wipe`, `unenroll`) need the administrator role. Operators
  can run scripts an administrator saved, not ones they type.
- Library app files are downloaded at `/dl/apps/{version}/{token}/...`
  (and the Apple manifest at `/mdm/apple/apps/...`). The token is an HMAC of
  the version id with the instance key, because the iOS installer presents
  no device identity. Agents check every download against the size and
  SHA-256 they received over their authenticated check-in. Uploading and deleting apps needs the administrator
  role; `apps.upload` with a `source_url` only reaches public HTTPS addresses.
- Changing a password ends every other session of that user.
- Failed sign-ins are limited per address and per email (10 in 15 minutes),
  counted in memory on each replica.
