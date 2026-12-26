---
title: Operations reference
description: Look up all registered REST operations and their MCP tool names and permissions.
sidebar:
  order: 5
---

Forest registers **99 operations** across 21 tags. Of these, 94 have MCP tool names.

Path values in the tables are relative to `/api/v1`. The role is the minimum in the registry. A write can also require a token scope, browser verification or a higher role for a particular action. See [authentication](authentication.md) and [MCP tool permissions](mcp.md).

## android

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `android.companion.set` | `PUT /android/companion` | admin | No | `android_companion_set` | Set the companion app that installs library apps |
| `android.devices.accept` | `POST /android/held/{device}/accept` | admin | No | `android_devices_accept` | Accept a held Android device |
| `android.devices.remove` | `DELETE /android/held/{device}` | admin | Yes | `android_devices_remove` | Remove a held Android device from the enterprise |
| `android.enterprise.adopt` | `POST /android/enterprise/adopt` | admin | No | `android_enterprise_adopt` | Connect an Android Enterprise that already exists in the project |
| `android.enterprise.complete` | `POST /android/enterprise/complete` | admin | No | `android_enterprise_complete` | Finish connecting an Android Enterprise by hand |
| `android.enterprise.signup` | `POST /android/enterprise/signup` | admin | No | `android_enterprise_signup` | Start connecting an Android Enterprise |
| `android.enterprise.unbind` | `DELETE /android/enterprise` | admin | Yes | `android_enterprise_unbind` | Disconnect the Android Enterprise |
| `android.key.delete` | `DELETE /android/service-account` | admin | Yes | `android_key_delete` | Remove the Google Cloud service account key |
| `android.key.upload` | `POST /android/service-account` | admin | No | `android_key_upload` | Upload the Google Cloud service account key |
| `android.status` | `GET /android/status` | viewer | No | `android_status` | Show how Android management is set up |
| `android.sync` | `POST /android/sync` | operator | No | `android_sync` | Read Android devices from Google now |

## api_tokens

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `api_tokens.create` | `POST /api-tokens` | admin | No | `api_tokens_create` | Create an API token for the REST API and MCP |
| `api_tokens.delete` | `DELETE /api-tokens/{id}` | admin | Yes | `api_tokens_delete` | Revoke an API token |
| `api_tokens.list` | `GET /api-tokens` | admin | No | `api_tokens_list` | List API tokens |

## apple

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `apple.csr.download` | `GET /apple/csr` | admin | No | `apple_csr_download` | Download the pending push request |
| `apple.csr.generate` | `POST /apple/csr` | admin | Yes | `apple_csr_generate` | Generate a push certificate request |
| `apple.push_cert.upload` | `POST /apple/push-certificate` | admin | No | `apple_push_cert_upload` | Install or renew the Apple push certificate |
| `apple.status` | `GET /apple/status` | viewer | No | `apple_status` | Check Apple enrollment setup |

## apps

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `apps.delete` | `DELETE /apps/{id}` | admin | Yes | `apps_delete` | Delete an app and all its versions |
| `apps.get` | `GET /apps/{id}` | viewer | No | `apps_get` | Get an app with all its versions |
| `apps.installs` | `GET /apps/{id}/installs` | viewer | No | `apps_installs` | Which devices have an app, and at which version |
| `apps.list` | `GET /apps` | viewer | No | `apps_list` | List the app library |
| `apps.rename` | `POST /apps/{id}/rename` | admin | No | `apps_rename` | Rename an app in the library |
| `apps.upload` | `POST /apps/upload` | admin | No | `apps_upload` | Upload an app or a new version of one |
| `apps.versions.delete` | `DELETE /apps/{id}/versions/{version_id}` | admin | Yes | `apps_versions_delete` | Delete one version of an app |

## audit

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `audit.list` | `GET /audit` | admin | No | `audit_list` | Read the audit log, newest first |

## auth

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `auth.change_password` | `POST /auth/password` | viewer | No | Excluded | Change your own password |
| `auth.login` | `POST /auth/login` | public | No | Excluded | Sign in to the console |
| `auth.logout` | `POST /auth/logout` | public | No | Excluded | Sign out |
| `auth.me` | `GET /auth/me` | viewer | No | `auth_me` | Who the current credentials belong to |
| `auth.security` | `POST /auth/security` | viewer | No | Excluded | Manage second factors and verify a browser session |

## channels

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `channels.list` | `GET /channels` | viewer | No | `channels_list` | List management channels and whether they are ready |

## commands

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `commands.bulk` | `POST /commands` | operator | Yes | `commands_bulk` | Send a command to many devices |
| `commands.cancel` | `POST /commands/{id}/cancel` | operator | No | `commands_cancel` | Cancel a command that has no outcome yet |
| `commands.get` | `GET /commands/{id}` | viewer | No | `commands_get` | Get a command and its result |
| `commands.list` | `GET /commands` | viewer | No | `commands_list` | List commands, newest first |

## devices

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `devices.apps` | `GET /devices/{id}/apps` | viewer | No | `devices_apps` | Library apps on a device |
| `devices.command` | `POST /devices/{id}/commands` | operator | Yes | `devices_command` | Send a command to a device |
| `devices.compliance` | `GET /devices/{id}/compliance` | viewer | No | `devices_compliance` | Why a device is or is not compliant |
| `devices.delete` | `DELETE /devices/{id}` | admin | Yes | `devices_delete` | Delete a device record |
| `devices.get` | `GET /devices/{id}` | viewer | No | `devices_get` | Get one device with its inventory |
| `devices.list` | `GET /devices` | viewer | No | `devices_list` | List devices |
| `devices.merge` | `POST /devices/{id}/merge` | admin | Yes | `devices_merge` | Combine two records of the same machine |
| `devices.software` | `GET /devices/{id}/software` | viewer | No | `devices_software` | List software installed on a device |
| `devices.summary` | `GET /devices/summary` | viewer | No | `devices_summary` | Device totals for the dashboard |
| `devices.update` | `PATCH /devices/{id}` | operator | No | `devices_update` | Rename a device, assign it to a person or a team, or change its notes |

## enrollment

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `enrollment.info` | `GET /enroll/{secret}` | public | No | `enrollment_info` | What a device needs to enroll with a link |
| `enrollment_tokens.create` | `POST /enrollment-tokens` | admin | No | `enrollment_tokens_create` | Create an enrollment link |
| `enrollment_tokens.delete` | `DELETE /enrollment-tokens/{id}` | admin | Yes | `enrollment_tokens_delete` | Delete an enrollment link |
| `enrollment_tokens.list` | `GET /enrollment-tokens` | operator | No | `enrollment_tokens_list` | List enrollment links |
| `enrollment_tokens.revoke` | `POST /enrollment-tokens/{id}/revoke` | admin | No | `enrollment_tokens_revoke` | Stop an enrollment link from working |

## groups

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `groups.add_devices` | `POST /groups/{id}/devices` | operator | No | `groups_add_devices` | Add devices to a static group |
| `groups.create` | `POST /groups` | admin | No | `groups_create` | Create a device group |
| `groups.delete` | `DELETE /groups/{id}` | admin | Yes | `groups_delete` | Delete a device group |
| `groups.get` | `GET /groups/{id}` | viewer | No | `groups_get` | Get a device group |
| `groups.list` | `GET /groups` | viewer | No | `groups_list` | List device groups |
| `groups.remove_devices` | `POST /groups/{id}/devices/remove` | operator | No | `groups_remove_devices` | Remove devices from a static group |
| `groups.update` | `PATCH /groups/{id}` | admin | No | `groups_update` | Change a device group |

## people

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `people.assign_label` | `POST /people/assign-label` | operator | No | `people_assign_label` | Assign every device with an owner label to a person or a team |
| `people.create` | `POST /people` | operator | No | `people_create` | Add a person devices can be assigned to |
| `people.delete` | `DELETE /people/{id}` | admin | Yes | `people_delete` | Delete a person |
| `people.get` | `GET /people/{id}` | viewer | No | `people_get` | Get a person |
| `people.list` | `GET /people` | viewer | No | `people_list` | List people |
| `people.unmatched_labels` | `GET /people/unmatched-labels` | viewer | No | `people_unmatched_labels` | Owner labels not yet linked to a person |
| `people.update` | `PATCH /people/{id}` | operator | No | `people_update` | Change a person or the teams they are on |

## policies

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `policies.capabilities` | `GET /capabilities` | viewer | No | `policies_capabilities` | Which settings and commands each platform supports |
| `policies.create` | `POST /policies` | admin | No | `policies_create` | Create a policy |
| `policies.delete` | `DELETE /policies/{id}` | admin | Yes | `policies_delete` | Delete a policy |
| `policies.get` | `GET /policies/{id}` | viewer | No | `policies_get` | Get a policy |
| `policies.list` | `GET /policies` | viewer | No | `policies_list` | List policies |
| `policies.status` | `GET /policies/{id}/status` | viewer | No | `policies_status` | Per-device status of a policy |
| `policies.update` | `PATCH /policies/{id}` | admin | No | `policies_update` | Change a policy |

## scripts

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `scripts.create` | `POST /scripts` | admin | No | `scripts_create` | Save a script |
| `scripts.delete` | `DELETE /scripts/{id}` | admin | Yes | `scripts_delete` | Delete a saved script |
| `scripts.get` | `GET /scripts/{id}` | operator | No | `scripts_get` | Get a saved script |
| `scripts.list` | `GET /scripts` | operator | No | `scripts_list` | List saved scripts |
| `scripts.run` | `POST /scripts/{id}/run` | operator | Yes | `scripts_run` | Run a saved script on devices |
| `scripts.update` | `PUT /scripts/{id}` | admin | No | `scripts_update` | Replace a saved script |

## server

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `server.info` | `GET /server` | viewer | No | `server_info` | Version and endpoints of this server |

## settings

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `settings.get` | `GET /settings` | viewer | No | `settings_get` | Get instance settings |
| `settings.update` | `PATCH /settings` | admin | No | `settings_update` | Change instance settings |

## setup

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `setup.create_admin` | `POST /setup/admin` | public | No | Excluded | Create the first administrator |
| `setup.guide` | `GET /setup/guides/{id}` | viewer | No | `setup_guide` | Get one setup guide |
| `setup.guides` | `GET /setup/guides` | viewer | No | `setup_guides` | List setup guides with live progress |
| `setup.status` | `GET /setup/status` | public | No | `setup_status` | Whether this instance has been set up |

## software

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `software.list` | `GET /software` | viewer | No | `software_list` | List software across all devices with install counts |

## teams

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `teams.add_people` | `POST /teams/{id}/people` | operator | No | `teams_add_people` | Put people on a team |
| `teams.create` | `POST /teams` | admin | No | `teams_create` | Create a team |
| `teams.delete` | `DELETE /teams/{id}` | admin | Yes | `teams_delete` | Delete a team |
| `teams.get` | `GET /teams/{id}` | viewer | No | `teams_get` | Get a team |
| `teams.list` | `GET /teams` | viewer | No | `teams_list` | List teams |
| `teams.remove_people` | `POST /teams/{id}/people/remove` | operator | No | `teams_remove_people` | Take people off a team |
| `teams.update` | `PATCH /teams/{id}` | admin | No | `teams_update` | Rename a team or change its description |

## users

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `users.create` | `POST /users` | admin | No | `users_create` | Add a console user |
| `users.delete` | `DELETE /users/{id}` | admin | Yes | `users_delete` | Remove a console user |
| `users.list` | `GET /users` | admin | No | `users_list` | List console users |
| `users.update` | `PATCH /users/{id}` | admin | No | `users_update` | Change a console user |

## windows

| Operation ID | Method and path | Minimum role | Destructive | MCP tool | Summary |
| --- | --- | --- | --- | --- | --- |
| `windows.settings` | `POST /windows/settings` | admin | No | `windows_settings` | Configure Windows enrollment and polling |
| `windows.status` | `GET /windows/status` | viewer | No | `windows_status` | Check Windows enrollment settings |
