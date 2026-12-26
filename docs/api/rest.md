---
title: REST conventions
description: Send REST requests, page through lists and transfer files.
sidebar:
  order: 3
---

Use `https://forest.example.test/api/v1` as the base URL, replacing the fictional origin with your own. The public `GET /api/v1/openapi.json` describes each registered request and response.

## Request inputs

| Input | How to send it |
| --- | --- |
| Path | Replace each placeholder, such as `{id}` in `/devices/{id}`, with its URL-encoded value. |
| Query | Use the parameter names in OpenAPI. For string lists, send one comma-separated value. For integers and booleans, use a whole number or `true` / `false`. |
| JSON body | Set `Content-Type: application/json` and send the documented fields. Forest rejects unknown JSON fields. URL-bound fields belong in the URL. The binder reads the body first and applies the supplied URL values afterward. |
| Raw upload | Send the file bytes as the request body. Put other inputs in the path or query string and use `filename` to name the file. |

GET and DELETE operations take their inputs from the URL. JSON bodies are limited to 16 MiB. `POST /api/v1/apps/upload` accepts raw file data up to 4 GiB. You can also supply `source_url` as a query parameter pointing to a direct, publicly reachable HTTPS download. Use one upload method per request.

## Paginated responses

List operations use `op.Page`, which returns `items` and `total`. For an operation that accepts pagination, such as `devices.list`, `total` is the number of matching items before limiting and offsetting. Check OpenAPI to see whether a list accepts `limit` and `offset`. Some lists return all items together.

```json
{"items": [], "total": 0}
```

1. Request the first page with `limit=100&offset=0`. The default limit is 100, the maximum is 1000 and a negative offset becomes zero.
2. Keep the same filters and sort. Advance `offset` by the number of items returned until you reach `total` or get an empty page.

## Responses

| Status | Response |
| --- | --- |
| 200 | JSON for objects and lists. Downloads such as `GET /api/v1/apple/csr` return file bytes with the file's content type and, when named, an attachment filename. |
| 204 | The operation completed with an empty response body, for example deleting an API token. |
| 4xx or 5xx | Registered REST handlers return the [JSON error envelope](errors.md). |

A successful request that queues a command returns the command record. Read it again to see what the device did. Successfully completed non-GET operations produce an automatic audit entry unless marked `NoAudit`.
