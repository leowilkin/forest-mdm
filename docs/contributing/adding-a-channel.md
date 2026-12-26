---
title: Add or extend a channel
description: Integrate a device protocol using Forest's channel interface and capability declarations.
sidebar:
  order: 3
---

A channel owns a device management protocol. Use this when adding a channel under `internal/channel` or extending what an existing one supports. See the [architecture contract](../ARCHITECTURE.md#channels) and `internal/app/channel.go`.

1. Implement `app.Channel`. For a new channel, register it with `a.AddChannel` in `cmd/forest/main.go` before the API server is built. Keep channels independent. Use `*app.App` and its store for shared device state and keep protocol-specific code inside the channel.
2. Declare commands and setting keys per platform in `Info`. Include only features you can enforce or verify. The core uses these declarations to choose a command channel and filter policy specs. Check the resulting matrix at `GET /api/v1/capabilities`.
3. Register device-facing endpoints in `Routes` using method-qualified patterns and protocol-specific credentials. Use the channel ID as the prefix for operation IDs, settings, key-value buckets and routes where the protocol permits. Put administrative actions in [the operation registry](adding-an-operation.md) through `Operations`.
4. Implement a live `Guide`, `Ready` and `Enrollment`. A guide step is done when Forest can verify the prerequisite. Use the guide's form blocks to call registered operations. Make the enrollment flow usable by someone who has never configured the channel.
5. Call `Enroll` to attach the device and `Seen` and `UpdateFacts` when you receive check-ins and inventory. Only set `EnrollRequest.Reenroll` after authenticating the caller as the device that owns the existing link. A shared enrollment token by itself does not establish that identity.
6. Claim and finish commands with `ClaimCommands` and `FinishCommand`. Read `DesiredPolicies` and report results with `ReportPolicy`. Implement `Notify` to wake the device or do channel work immediately, according to the protocol.
7. Keep shared protocol state in the database. Start workers in `Start`, stop them when its context ends and make them safe with multiple replicas. Keep secrets in encrypted settings or encrypted channel-private values and out of logs and operation responses.

Exercise enrollment, authenticated check-in and the new behavior in a test. Use the [development guide](development.md#write-a-test) for the harness and test database.
