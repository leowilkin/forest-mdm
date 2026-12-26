---
title: API authentication
description: Set up the first administrator and use a session or API token to authenticate.
sidebar:
  order: 2
---

Use HTTPS for a deployed server. Keep passwords, setup codes, session cookies and tokens in protected storage.

## Create the first administrator through REST

You need the current setup code from the server log or the value configured as `FOREST_SETUP_CODE`.

1. Set the server origin and check whether it already has a user.

   ```sh
   forest=https://forest.example.test
   curl -fsS "$forest/api/v1/setup/status"
   ```

2. If `initialized` is false, submit the setup code, email and a password of at least 10 characters. Run the example with your own values on a private terminal.

   ```sh
   curl -fsS -X POST "$forest/api/v1/setup/admin" \
     -H 'Content-Type: application/json' \
     --data-binary @- <<'JSON'
   {
     "setup_code": "ABCDE-FGHIJ-KLMNO-PQRST",
     "email": "admin@example.test",
     "name": "Forest Admin",
     "password": "replace-this-example-password"
   }
   JSON
   ```

3. Check that the response shows role `admin` and that the status endpoint now returns `initialized: true`. The POST also sets a session cookie. Sign in through the console to complete account verification before doing administrative work.

Forest ignores case, spaces and dashes in the setup code. If you see `setup_code: that is not the setup code from the server log` or `this instance is already set up; sign in instead`, see [setup code help](../help/setup-code.md).

## Use a browser session

1. Sign in through the console. The REST equivalent is `POST /api/v1/auth/login` with `email` and `password`. A successful password check sets the HttpOnly `forest_session` cookie with `SameSite=Lax`.
2. Complete [account verification](../manage/users-and-roles.md) if required. Administrators must set up an authenticator app or passkey, and other roles can opt in. Passkeys require a configured public HTTPS address and a browser on that origin.
3. For cookie-authenticated requests, send the cookie and add `X-Forest-Request: 1` on writes. Use the same HTTPS origin. A successful `GET /api/v1/auth/me` identifies the session, while a protected read such as `GET /api/v1/devices` also checks account verification.
4. Sign out in the console or send `POST /api/v1/auth/logout`. Forest removes the session and expires the cookie. Under **Settings → Your account** you can also sign out another session. Changing your password ends other sessions.

Sessions last at most 14 days. The inactivity limit defaults to 30 minutes and can be set from 5 to 480 minutes. Ordinary protected API reads do not refresh it. Most session writes require verification within five minutes. Wipe, unenroll and raw command requests, Android enterprise disconnection and removal of held Android devices require approval for the exact request. Those approvals last less than one minute and are consumed on use.

## Create, use and revoke an API token

An administrator with a verified browser session can create a token for an integration.

1. Open **Settings → API tokens → New token**. Give it a name, choose a role and enter the days until expiry. An empty lifetime means the token does not expire.
2. Enter exact operation IDs under **Write scopes**, separated by commas. Leave this field blank for reads only. Choose **Create token** and copy the `fst_` secret. Forest stores the credential as a hash and shows the full secret only on creation.
3. Send `Authorization: Bearer <token>` on every REST or MCP request. With a bearer header present, Forest uses that credential even if a session cookie is also present. Check the token with `GET /api/v1/auth/me` and confirm `type` is `token`.
4. To retire a token or replace a lost secret, select **Revoke** for that token and confirm **Revoke token**. The REST equivalent is `DELETE /api/v1/api-tokens/{id}`. Use a verified administrator session or an admin token with the `api_tokens.delete` scope.

The REST creation endpoint is `POST /api/v1/api-tokens`. Send a recently verified administrator's session cookie and `X-Forest-Request: 1` with JSON like this. The response includes the one-time `token` and the token record's `id`.

```json
{
  "name": "Inventory export",
  "role": "viewer",
  "expires_in_days": 30,
  "scopes": []
}
```

| Role | Access |
| --- | --- |
| `viewer` | Read operations available to viewers. |
| `operator` | Viewer access and operations such as sending supported commands and managing static group membership, with scopes for writes. |
| `admin` | Operator access and administrator operations, with scopes for writes and a browser session for token creation. |

A scope authorizes the operation within the role, including any action its inputs permit. An admin token scoped to `devices.command` can wipe a supported device without a browser confirmation. Reads use the role alone. Forest rejects scope entries for GET operations, browser-only operations, token creation, unknown IDs and operations above the selected role. Token creation requires a session even though the operation appears in MCP.

The account-security migration invalidates existing sessions and leaves old API tokens with empty write scopes. Sign in again after that migration. Replace an existing token if its integration needs to write.

If Forest returns `sign in or send an API token`, check the credential and expiry. If it returns `create a token with the … scope`, use a token that includes that operation ID and has the required role. See the [error reference](errors.md) and [REST examples](examples.md).
