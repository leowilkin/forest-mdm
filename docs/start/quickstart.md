---
title: Quickstart
description: Start Forest with Docker Compose, create the first administrator and sign in to the console.
sidebar:
  order: 2
---

This page takes you from nothing to a signed-in console on one machine. The
result is good for trying Forest out. Apple and Windows MDM need a trusted HTTPS
address the devices can reach. Android Enterprise setup needs an HTTPS address
your browser can reach. You can add HTTPS afterwards.

You need:

- a copy of the Forest repository
- Docker with Compose v2 (the `docker compose` command)
- an authenticator app, because administrators must use a second sign-in step

## 1. Start the server

From the root of the repository:

```sh
docker compose -f deploy/compose/compose.yaml up --build -d --wait
```

The first run builds the image, so it takes longer than later ones. The command
returns when the server is healthy. Check it yourself with:

```sh
curl -fsS http://localhost:8080/readyz
```

The answer is `ok`.

By default Forest listens on port 8080 of this machine only. Set `PORT` to use
another port. Data is kept in a Docker volume.

## 2. Find the setup code

The first administrator is created with a code that only someone with access to
the server log can read:

```sh
docker compose -f deploy/compose/compose.yaml logs forest
```

Look for the line `Forest setup code:` followed by four groups of five
characters. If there are several, use the last one. Forest generates a new code on restart until an administrator exists,
unless you set a fixed code. To choose the code yourself,
set `FOREST_SETUP_CODE` for the server.

## 3. Create the administrator

1. Open `http://localhost:8080`. The **Welcome to Forest** page appears.
2. Fill in **Setup code**, **Your name** (optional), **Email** and **Password**
   (at least 10 characters). Capitals, dashes and spaces in the code do not
   matter.
3. Select **Create administrator**.
4. Forest asks you to add a second factor. Confirm your password if asked, then
   select **Add authenticator app**. Scan the QR code, or enter the setup secret
   by hand, then type the **Six-digit code** and select **Verify**. Passkeys work
   once Forest has a permanent HTTPS address.
5. Save the recovery codes somewhere safe outside Forest and select **I saved my
   codes**. They are shown only once. Each code works once, and they are your way
   in if you lose the authenticator.

You are now signed in and on the **Setup** screen.

## 4. Name your organization

1. Under **Name your organization**, enter the **Organization name** and select
   **Save**. People see this name when they enroll a device.
2. Under **Set the server address**, enter the address that devices use to
   reach Forest in **Public address**, then select **Save address**.

`http://localhost:8080` only works for enrolling the computer Forest runs on. To
enroll other devices, [set up HTTPS](../self-hosting/https-and-proxies.md) and
enter that address, such as `https://forest.example.test`.

:::caution
Choose the address you mean to keep. Devices that are already enrolled continue
to use the old address when you change it.
:::

## Check that it worked

The first steps in **Setup** are marked as done, and **Overview** opens without
an error. The remaining steps connect platforms and enroll a device.

## Stop and start

```sh
docker compose -f deploy/compose/compose.yaml down
docker compose -f deploy/compose/compose.yaml up -d --wait
```

:::danger
`docker compose down -v` also deletes the volume, which holds the database and
the instance key. Every enrolled device would have to be enrolled again.
:::

## If something goes wrong

| What you see | What to do |
|---|---|
| `that is not the setup code from the server log` | Read the log again and use the current code. A restart changes a generated code |
| `too many wrong setup codes; wait a few minutes` | Wait 15 minutes, then try with the last code in the log |
| `this instance is already set up; sign in instead` | An administrator exists. Go to the sign-in page |
| No setup code in the log | An administrator already exists. Sign in instead |
| `Use at least 10 characters.` | Choose a longer password |
| Port 8080 is already in use | Start with another port, such as `PORT=8090 docker compose -f deploy/compose/compose.yaml up --build -d --wait`, and open that port instead |

## Next

- [Enroll your first device](first-device.md)
- [Choose a permanent deployment](../self-hosting/overview.md)
- [Give other people access](../manage/users-and-roles.md)
