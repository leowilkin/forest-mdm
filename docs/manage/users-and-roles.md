---
title: Console users and roles
description: Add people who can sign in to Forest, choose their role, protect their accounts, and create API tokens.
sidebar:
  label: Users and roles
  order: 10
---

Accounts let people sign in to the console. They are separate from the
[people](people-and-teams.md) that devices are assigned to. Accounts and API tokens
are managed by administrators under **Settings**.

## Roles

| Can | Viewer | Operator | Admin |
|---|---|---|---|
| See devices, people, groups, policies, apps, commands and compliance | Yes | Yes | Yes |
| See saved scripts and enrollment links | No | Yes | Yes |
| Edit device details and assign devices | No | Yes | Yes |
| Add and edit people, manage team and static group members | No | Yes | Yes |
| Send commands such as lock, restart and message | No | Yes | Yes |
| Run saved scripts | No | Yes | Yes |
| Run typed scripts, install apps by command, send native commands | No | No | Yes |
| Wipe or unenroll a device, merge or delete records | No | No | Yes |
| Create and change policies, groups, teams, scripts, apps and enrollment links | No | No | Yes |
| Manage accounts, API tokens, settings and platform setup | No | No | Yes |
| Read the audit log | No | No | Yes |

Give each person the lowest role that lets them do their work.

## Add an account

1. Open **Settings**, then **Console access**, and select **Add an account**.
2. Fill in **Email**, **Name**, **Role** and a **Password** of at least 10
   characters.
3. Select **Add account**.
4. Give the person the password yourself. Forest does not send email. Ask them to
   change it under **Settings**, **Your account**.

A new administrator has to add a second factor at the first sign-in.

Keep at least two administrators, so that one can help the other.

## Change or remove an account

In the account's menu under **Console access**:

- **Edit** changes the name, role or password. Setting a new password signs the
  person out everywhere.
- **Turn off sign-in** keeps the account and blocks it. **Allow sign-in again**
  undoes that.
- **Remove** deletes the account. What the person did stays in the audit log.

The console blocks changing your own role, turning off your own sign-in and
removing yourself. The server requires at least one enabled administrator.

## Second factor

Each person manages their own under **Settings**, **Your account**, **Account
security**. Administrators must have an authenticator app or a passkey. For others it
is optional; once added, it is asked for at every sign-in.

- **Add authenticator app**: scan the QR code, enter the **Six-digit code** within 5
  minutes and select **Verify**.
- **Add a passkey**: needs the server's address to be a permanent HTTPS address.

After either, Forest shows recovery codes once. Store them outside Forest. Each works
once to verify a sign-in. Adding, replacing or removing a factor invalidates
old codes and signs out other sessions. Forest issues new codes if a second
factor is still enabled. **Replace recovery codes** also makes a new set.

An administrator cannot remove their last factor. Add another one first.

:::caution[Lost authenticator and lost codes]
No administrator can reset another person's second factor. Another administrator has
to remove the account and add it again. If the only administrator loses both, nobody
can do that from the console.
:::

## Confirming your identity

Before a change is saved, Forest asks you to confirm who you are if you have not done
so in the last 5 minutes. Use your authenticator, a passkey or a recovery code. Without
a second factor, use your password.

Wiping, unenrolling, sending a native command, disconnecting the Android enterprise
and removing a held Android device ask every time.

## Sessions and passwords

- You are signed out after 30 minutes without session activity. Ordinary API
  reads do not refresh this timer. Change it under **Sign out
  after inactivity (minutes)**, from 5 to 480, and select **Save timeout**. A session
  never lasts longer than 14 days.
- **Active sessions** lists where you are signed in. **Sign out session** ends one.
- **Change your password** signs you out everywhere else.

If you forgot your password, ask another administrator to set a new one under
**Settings**, **Console access**, **Edit**.

## API tokens

A token lets a script, an integration or an AI assistant use Forest without a
person's password.

1. Open **Settings**, then **API tokens**, and select **New token**.
2. Fill in:
   - **Name**: what will use it
   - **Role**: the most the token can do
   - **Write scopes**: the operations it may use to change something, separated by
     commas, such as `devices.command, scripts.run`. Leave it empty for a token that
     only reads
   - **Stops working after (days)**: 90 unless you change it
3. Copy the token now. Forest does not show it again.

A token needs both the role and the scope for a change. Password sign-in
creates a browser session. Account-security changes and API token creation
require a session.

**Revoke** stops a token at once. See [API authentication](../api/authentication.md)
for how to use one.

## If something goes wrong

| Message | What to do |
|---|---|
| `wrong email or password` | Check both. An account whose sign-in is turned off gives the same message |
| `too many failed sign-ins; wait a few minutes` | Wait 15 minutes. The limit is 10 failures for an address or an account |
| `verification failed. Try a new code or another method` | Wait for the next code and check the clock on your phone |
| `wait five minutes before trying again` | Too many wrong codes. Wait |
| `start authenticator setup again` | The setup took longer than 5 minutes. Start over |
| `set the permanent HTTPS address in Settings before using passkeys` | Set the **Server address**, or use an authenticator app |
| `add another factor before removing this one` | Add a second factor first |
| `a user with this email already exists` | Edit that account |
| `this is the last administrator` | Make someone else an administrator first |
| `create a token with the X scope` | Create a new token that lists that operation under **Write scopes** |
| `sign in through the console` | Tokens cannot use this operation |

## Operations

| Operation | Role |
|---|---|
| `users.list`, `users.create`, `users.update`, `users.delete` | Admin |
| `api_tokens.list`, `api_tokens.create`, `api_tokens.delete` | Admin |

## Next

- [See what people did](audit-log.md)
- [Security overview](../self-hosting/security.md)
