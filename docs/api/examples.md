---
title: REST examples
description: List devices, create an enrollment link, queue a command and assign a policy with curl.
sidebar:
  order: 7
---

These examples use `curl` and [API tokens](authentication.md). Set the Forest origin to yours and store each named token in its own local file readable only by you. The examples expand authorization headers into curl arguments, which can be visible to local process inspection. Use a client with protected credential handling for production automation.

```sh
forest=https://forest.example.test
```

## List devices

1. Save a viewer token in `viewer.token`.
2. Read the first page of enrolled devices, most recent check-in first.

   ```sh
   curl -fsS -H "Authorization: Bearer $(cat viewer.token)" \
     "$forest/api/v1/devices?status=enrolled&sort=-last_seen&limit=10&offset=0"
   ```

3. Check `items` and `total`. Keep the `id` of the device you need.

## Create an enrollment link

1. Set the public address and complete setup for the device's channel. Save an admin token with the `enrollment_tokens.create` scope in `enrollment.token`.
2. Create a one-use link that expires after one day.

   ```sh
   curl -fsS -X POST "$forest/api/v1/enrollment-tokens" \
     -H "Authorization: Bearer $(cat enrollment.token)" \
     -H 'Content-Type: application/json' \
     --data '{"name":"Lab laptop","max_uses":1,"expires_in_days":1}'
   ```

3. Check the returned `url` and share it privately with the person enrolling the device. If `url` is empty, check the public address. See [enrollment links](../platforms/enrollment-links.md).

## Queue an inventory refresh

1. Save an operator token with the `devices.command` scope in `commands.token`. Replace the fictional ID below with your enrolled device's ID. Check that the device lists `refresh` in `supported_commands`.

   ```sh
   device_id=dev-example
   curl -fsS -H "Authorization: Bearer $(cat commands.token)" \
     "$forest/api/v1/devices/$device_id"
   ```

2. Queue the refresh.

   ```sh
   curl -fsS -X POST "$forest/api/v1/devices/$device_id/commands" \
     -H "Authorization: Bearer $(cat commands.token)" \
     -H 'Content-Type: application/json' \
     --data '{"type":"refresh"}'
   ```

3. Replace the fictional command ID with the response's `id`, then check `status` and any `error`.

   ```sh
   command_id=cmd-example
   curl -fsS -H "Authorization: Bearer $(cat commands.token)" \
     "$forest/api/v1/commands/$command_id"
   ```

   If the command has no result yet, see [commands that stay queued or fail](../help/command-delivery.md).

## Assign an existing policy to a group

1. Save an admin token with the `policies.update` scope in `policies.token`. Get the policy ID and group ID from `GET /api/v1/policies` and `GET /api/v1/groups`. Check the policy's existing `group_ids`.
2. Replace the fictional policy and group IDs, and include every group you want the policy assigned to. The request replaces the entire assignment list.

   ```sh
   policy_id=pol-example
   curl -fsS -X PATCH "$forest/api/v1/policies/$policy_id" \
     -H "Authorization: Bearer $(cat policies.token)" \
     -H 'Content-Type: application/json' \
     --data '{"group_ids":["grp-example"]}'
   ```

3. Check the returned `group_ids` and `enabled` value. After devices check in, read `GET /api/v1/policies/{id}/status` for their application status. See [policies](../manage/policies.md).

Use `-sS -i` in place of `-fsS` to include the HTTP status and [JSON error](errors.md) when diagnosing a request. If the connection dropped after you sent a write, check the operation’s result in Forest before sending the write again.
