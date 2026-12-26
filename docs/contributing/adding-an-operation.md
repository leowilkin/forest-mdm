---
title: Add an operation
description: Register one operation and expose it consistently over REST, OpenAPI and MCP.
sidebar:
  order: 2
---

Use this when adding a capability an administrator, integration or MCP client needs. Read the [architecture contract](../ARCHITECTURE.md#operations-write-once-served-three-ways) and find an existing registration with a similar request.

1. Add one `op.Register` call to the appropriate registrar in `internal/api` or the channel's `Operations` method. Set a stable dotted `ID`, HTTP method, path relative to `/api/v1`, tag and minimum role. Give it a plain-language `Summary` and describe any device effects or prerequisites in `Description`.
2. Define a flat input struct. Give each exposed field a `json` tag and describe it with `jsonschema` where helpful. Use `path:"id"` for `{id}` and `query:"name"` for query parameters. The other fields are the REST JSON body and all exposed fields are MCP arguments. GET and DELETE inputs use only path and query fields.
3. For raw uploads, use one `*op.Upload` field tagged `json:"-"` on a POST. Use path and query tags for all other inputs. Provide an alternative MCP input, such as `source_url` in `apps.upload`.
4. Return a struct, `op.Page[T]` for a list, `op.Empty` for no content or `*op.File` for a download. Return empty slices as `[]`. Use `*op.Error` helpers for caller-fixable problems. `store.ErrNotFound` becomes a 404 and unexpected errors are logged as internal errors.
5. Set `Destructive` for operations that can irrevocably delete data or disrupt a device. Use `NoMCP` for browser-only operations. The registry checks roles and the authorization hook, and records successful non-GET operations unless marked `NoAudit`. Keep any input-specific role checks in the operation, such as requiring an administrator for wipe commands.
6. Verify the REST route, its OpenAPI schema and the MCP tool where applicable. `TestOpenAPIAndMCPCoverEveryOperation` checks that MCP has the tools advertised by OpenAPI and exercises calls. Test behavior through the normal entry point with the appropriate role and scope.

If you change a schema used by the console, regenerate its types from your running local server.

```sh
(
  cd web
  FOREST_URL=http://localhost:8080 pnpm gen:api
)
```

Update the [operations reference](../api/operations.md) with the registration metadata.
