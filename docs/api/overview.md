---
title: API and MCP overview
description: Find the Forest administration API, OpenAPI document and MCP tools.
sidebar:
  order: 1
---

Forest registers each administrative operation once. The registry serves it as a REST endpoint under `/api/v1`, describes it in the OpenAPI 3.1 document and exposes it as an MCP tool unless it is marked browser-only. REST and MCP use the same handlers and authorization rules.

1. Fetch `GET /api/v1/openapi.json` from your Forest server. The document is public and reflects the channels in that server. Look for `operationId`, `x-role` and, where provided, `x-mcp-tool`.
2. [Create an API token](authentication.md) with the role and write scopes you need.
3. Call `GET /api/v1/auth/me` or the MCP tool `auth_me` to check the credential type, name and role.

The [operations reference](operations.md) lists the minimum role and MCP name for each operation. See the [REST conventions](rest.md), [worked examples](examples.md) or [MCP connection steps](mcp.md) to start calling them.
