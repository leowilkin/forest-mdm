---
title: API errors
description: Read the REST error envelope and look up Forest's machine-readable codes.
sidebar:
  order: 6
---

REST operation failures return the HTTP status and an `error` object containing a stable `code` and a human-readable `message`. When Forest supplies extra details, they appear in `fields`, usually keyed by input name.

```json
{
  "error": {
    "code": "invalid",
    "message": "limit: must be a whole number",
    "fields": {"limit": "must be a whole number"}
  }
}
```

| HTTP status | Code | Meaning or next step |
| --- | --- | --- |
| 400 | `bad_request` | Fix malformed JSON or a request that the operation cannot accept. |
| 401 | `unauthorized` | Sign in again or send a valid API token. |
| 401 | `bad_credentials` | Check the email and password. A disabled account returns the same code. |
| 403 | `forbidden` | Check the role, write scope or action-specific permission. |
| 403 | `mfa_required` | Complete account verification in the console. |
| 403 | `reauth` | Verify your identity again. An action-specific response can include `fields.grant` for the console verification flow. |
| 404 | `not_found` | Check the resource ID, HTTP method and endpoint path. |
| 404 | `google_not_found` | Check whether the Android Management resource still exists in Google. |
| 409 | `conflict` | Read the message and resolve the conflicting state before retrying. |
| 409 | `not_configured` | Finish setup for the feature or channel. |
| 409 | `erase_required` | Review the Android removal message before deciding whether to approve erasure. |
| 409 | `google_api_disabled` | Enable the Android Management API for the Google Cloud project, wait and retry. |
| 409 | `google_error` | Check the returned Google error message. |
| 409 | `google_key_rejected` | Create a new service account JSON key and upload it. |
| 409 | `google_permission` | Check the service account's Android Management User role in the project. |
| 409 | `google_unreachable` | Check whether Forest can reach the Android Management API. |
| 413 | `too_large` | Reduce the JSON request or app file to the operation's size limit. |
| 422 | `invalid` | Correct the input indicated in `error.fields`. |
| 422 | `details_needed` | Upload the Mac disk image again with the `identifier` and `version` query parameters or MCP arguments. |
| 429 | `too_many_attempts` | Wait for the setup-code or password attempt window to clear before retrying. |
| 429 | `rate_limit` | Wait five minutes before retrying account verification. |
| 429 | `google_quota` | Wait a minute before retrying the Google request. |
| 500 | `internal` | Check the Forest server log for the operation and details. |

These codes describe the administration API. Health checks and device protocols have their own responses. MCP returns operation failures as tool errors with the message in the text content. An unauthenticated MCP HTTP request returns the JSON `unauthorized` envelope.
