# REST and MCP

Forest serves OpenAPI 3.1 at `/api/v1/openapi.json`. The document reflects
the channels and operations in the running binary. Use HTTPS outside a local
trial. Keep credentials out of URLs, history, logs and shared terminal output.

## First setup with or without the console

In the console, create the first administrator with the latest setup code.
Then create an expiring API token under Settings. Start with the viewer role.
Copy the token to a secret manager when it is displayed.

For a local checkout with no console, run this Python 3 example while the
server is still uninitialized. It prompts privately, creates the administrator
and saves a 30-day viewer token in a new owner-only file. Run from a private
directory outside your checkout. If already initialized, replace the setup
request with `post("/auth/login", {"email": email, "password": password})`
using your existing administrator credentials.

```python
import getpass, http.cookiejar, json, os, urllib.request

base = "http://localhost:8080/api/v1"
jar = http.cookiejar.CookieJar()
client = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))

def post(path, body):
    req = urllib.request.Request(base + path, json.dumps(body).encode(),
        {"Content-Type": "application/json", "X-Forest-Request": "1"})
    with client.open(req) as response:
        return json.load(response)

email = input("Administrator email > ")
password = getpass.getpass("Password (10+ characters) > ")
post("/setup/admin", {"email": email, "password": password,
                      "setup_code": getpass.getpass("Setup code > ")})
with os.fdopen(os.open("viewer.token", os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w") as f:
    f.write(post("/api-tokens", {"name": "inventory", "role": "viewer",
                                 "expires_in_days": 30})["token"])
```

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
