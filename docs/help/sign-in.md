---
title: Get back into the console
description: Troubleshoot rejected credentials, expired sessions and forgotten passwords.
sidebar:
  order: 4
---

Use this if you have a Forest console account. If you are enrolling a device, use your administrator's [enrollment link](../platforms/enrollment-links.md).

1. Open the configured origin over HTTPS. Check that you are using the email for your Forest account. If you see `wrong email or password` and the credentials are correct, ask an administrator to check whether the account is disabled.
2. If you forgot the password, ask another administrator to open **Settings → Console access**, choose **Edit** in your account's menu, enter a **New password** and save. This signs you out everywhere. The administrator must give you the new password directly.
3. Sign in with the new password and complete verification if prompted. Open **Settings → Your account** to change the temporary password.

## If something goes wrong

- If Forest says `too many failed sign-ins; wait a few minutes`, wait 15 minutes after the last failed attempts. The password limiter counts failures per address and per email.
- If you return to sign-in immediately, check the HTTPS origin and [proxy configuration](../self-hosting/https-and-proxies.md). A Secure cookie requires HTTPS. In a multi-replica deployment, confirm that all replicas use the same database.
- If Forest says `complete account verification first`, use an enrolled authenticator, passkey or unused recovery code as offered in the verification dialog. If Forest says `wait five minutes before trying again`, wait before retrying verification.
- Forest provides no self-service forgotten-password reset or command to reset the only administrator's password. The setup code applies only to initial setup. Another administrator can change a password, but the user still needs any configured second factor. See [users and roles](../manage/users-and-roles.md) for account security.
