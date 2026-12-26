---
title: Connect an MCP client
description: Configure Streamable HTTP and understand how Forest exposes administrative tools.
sidebar:
  order: 4
---

You need an MCP client that supports remote Streamable HTTP and an [API token](authentication.md). A viewer token gives an integration access to viewer tools.

1. Add `https://forest.example.test/mcp` as a **Streamable HTTP** server, replacing the fictional host with your Forest server. For a local trial use `http://localhost:8080/mcp`. The endpoint is at the origin root.
2. Configure the client to send `Authorization: Bearer <token>` on every request. Use the client's protected credential setting. Forest uses stateless Streamable HTTP with JSON responses.
3. List tools and call `auth_me`, `setup_guides` or `devices_list`. Check that the result shows the expected account or fleet.

## Tool names and permissions

Forest changes dots to underscores in operation IDs. For example, `apple.csr.download` becomes `apple_csr_download`. Each tool takes one argument object containing the REST path, query and body inputs together under their JSON field names. See `x-mcp-tool` in OpenAPI and the [operations reference](operations.md).

The five browser-only operations are `setup.create_admin`, `auth.login`, `auth.logout`, `auth.change_password` and `auth.security`. Forest filters the remaining tool list by role. Write scopes are checked at call time, so a listed tool can still return a scope error. Token creation is listed for administrators but requires a browser session. The endpoint can also recognize an authenticated Forest session cookie, with `X-Forest-Request` on POSTs and session verification enforced by the operation.

Forest sets `readOnlyHint` for GET operations and `destructiveHint` from the registry's destructive flag. These are client annotations. Review what the operation does and confirm the target before approving a write. A write scope permits the full operation within the token's role.

Raw upload bodies are unavailable through MCP. For `apps_upload`, pass `source_url` instead. Downloads return text with the filename and content type followed by the contents, using a `base64:` prefix for bytes that are not UTF-8. Regular JSON results include both structured content and text.

## If something goes wrong

- If the connection returns `send an API token as Authorization: Bearer <token>; create one under Settings`, check the header and whether the token is expired or revoked.
- If a tool is missing, compare your token role with the [reference](operations.md). If a tool call reports `create a token with the … scope`, the credential needs that exact operation ID.
- Operation failures appear as tool errors with text. See the [error reference](errors.md) for the corresponding REST codes.
