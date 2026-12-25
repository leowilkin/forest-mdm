# REST and MCP

Forest serves OpenAPI 3.1 at `/api/v1/openapi.json`. The document reflects
the channels and operations in the running binary. Use HTTPS outside a local
trial. Keep credentials out of URLs, history, logs and shared terminal output.

## Sign in and create a token

Create the first administrator in the console with the setup code. Add an
authenticator app or a passkey. Passkeys require a configured public HTTPS
address and a browser on that origin. If the address is unset, enroll an
authenticator first, set the address in Settings, then add a passkey under
Settings → Your account. The password remains the first sign-in step.

Save all ten single-use recovery codes in a password manager. Changing your
factors or replacing codes invalidates earlier codes and ends other sessions.
Keep a second factor available before changing the public hostname.
Administrators must keep at least one factor. Other users can opt in.

All dashboard changes require verification within five minutes. Wipe,
unenroll, raw device commands and Android enterprise or held-device removal
require a new confirmation tied to the exact request. Each approval expires
after one minute or one attempt. If an authenticator code was just accepted,
wait for the next code. Sessions time out after 30 minutes of inactivity by
default. Choose 5 to 480 minutes or sign out another session in Your account.

Under Settings → API tokens, choose the lowest role and shortest lifetime
that work. Store the token when shown. The examples below assume a local
owner-only file named `viewer.token`. Reads follow the role. Writes also
require an exact operation ID in the token's `scopes` array, for example
`["groups.create"]`. A scope covers the entire operation within the role.
An admin token with `devices.command` can wipe devices without a prompt.
Tokens cannot create tokens. REST and MCP apply the same restrictions.

**Upgrade impact.** The security migration signs out existing sessions.
Existing tokens retain reads only. Replace tokens used by automation that
writes. Keep the Forest encryption key with database backups and upgrade
all replicas together so an older server cannot accept restricted sessions.

## Read the fleet

```sh
base=http://localhost:8080
curl -fsS -H "Authorization: Bearer $(cat viewer.token)" "$base/api/v1/setup/guides"
curl -fsS -H "Authorization: Bearer $(cat viewer.token)" "$base/api/v1/devices?limit=10"
curl -fsS -H "Authorization: Bearer $(cat viewer.token)" "$base/api/v1/capabilities"
```

For production use a client that loads tokens directly from a secret manager.
The shell examples expose the expanded header to local process inspection.
Use `Content-Type: application/json` for writes. A `401` indicates missing or
invalid credentials. A `403` indicates insufficient access. Read the JSON
`error.message` and `error.fields` for validation failures. Commands are
asynchronous. Query `GET /api/v1/commands/{id}` for the outcome.

## Connect an MCP client

1. Add a remote server using **Streamable HTTP** at
   `https://mdm.example.org/mcp`. Use `http://localhost:8080/mcp` for the
   local trial. The endpoint is at the origin root.
2. Configure the `Authorization` header with `Bearer ` followed by the raw
   `fst_` token. Use the client's protected credential field. Reconnect.
3. List tools and call `setup_guides` or `devices_list`. The server filters
   tools by role. Start with read-only access. Review target devices and
   explicitly approve any action that changes them.

Administrative API operations are MCP tools. The OpenAPI `x-mcp-tool`
extension gives the exact name. Browser-only setup, login, logout and
password changes are excluded. MCP accepts path, query and body fields
together as tool arguments. To retire an integration, revoke its token in
Settings or use `DELETE /api/v1/api-tokens/{id}` as an administrator.
