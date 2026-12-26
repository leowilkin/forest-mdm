---
title: People and teams
description: Record who uses each device, share devices with a team, and sort out old owner labels.
sidebar:
  order: 2
---

People and teams say who a device belongs to. They also let
[dynamic groups](groups.md#dynamic-groups) follow your organization, so a new
laptop gets the right policies when you assign it to someone.

A person here cannot sign in to Forest. Accounts that sign in are managed under
[**Settings, Console access**](users-and-roles.md).

Everyone can view people and teams. Operators can add and edit people, assign
devices and change team members. Admins can also create, edit and delete teams, and
delete people.

## Add a person

1. Open **People** and select **Add a person**.
2. Fill in **Name**. The rest is optional:
   - **Email**: must not belong to another person in Forest.
   - **ID in another directory**: the person's identifier in a school or staff
     system. It must be unique too.
   - **Teams**: one or more.
3. Save.

Forest does not connect to a directory. To keep people in step with one, use the
`people.*` operations with the directory ID.

## Assign devices to a person

From the person:

1. Open the person and select **Assign devices**.
2. Choose the devices and confirm.

Or open the device, choose **Edit details**, and set **Assigned to**.

A device has at most one person. Assigning it to someone else moves it. Use
**Unassign** on the person's page to take it away.

## Create a team

1. Open **People**, then the **Teams** tab, and select **New team**.
2. Enter a name, and a description if you like.
3. Open the team. Use **Add people** for its members, and **Assign shared devices**
   for devices that belong to the team and to no one person.

A person can be on several teams. A device can have one team of its own, and
assigning it to another team moves it.

A device counts as being on a team when the team owns it, or when the person it is
assigned to is on that team.

**Groups that follow this team** lists the dynamic groups whose rule names the
team.

## Give a team its own policy

1. Create the team and assign its devices.
2. [Create a dynamic group](groups.md#create-a-group) with the rule **On any of
   these teams**.
3. [Assign a policy](policies.md) to that group.

## Sort out old owner labels

Earlier versions of Forest stored the owner as free text. Labels that were email
addresses became people when the server was upgraded. The rest are listed on the
**People** screen under **Owner labels to sort out**.

For each label, choose a person or team under **Assign its devices to** and
select **Assign**. Forest assigns matching devices that have neither a person
nor a team and clears their label. Add the person or team first if it is missing.

The card disappears when no labels are left.

## Delete a person or a team

Open the person or team and select **Delete**. Devices are not deleted; they stay
in Forest without that owner.

Forest refuses while a group rule names the person or team. Change that rule
first.

## If something goes wrong

| Message | What to do |
|---|---|
| `give the person a name`, `give the team a name` | Fill in the name |
| `write a plain address such as someone@example.test` | Enter only the address, without a name around it |
| `ADDRESS already belongs to NAME` | Open that person instead of adding a second one |
| `external id ID already belongs to NAME` | Check the directory ID |
| `a team named "NAME" already exists` | Use another name |
| `the rule of group NAME names this person; change that rule first` | Edit the group's rule. If you see no person in the console, the rule was set through the API: change `person_ids` there |
| `the rule of group NAME uses this team; change that rule first` | Edit the group's rule |

## Operations

| Operation | Role |
|---|---|
| `people.list`, `people.get`, `people.unmatched_labels` | Viewer |
| `people.create`, `people.update`, `people.assign_label` | Operator |
| `people.delete` | Admin |
| `teams.list`, `teams.get` | Viewer |
| `teams.add_people`, `teams.remove_people` | Operator |
| `teams.create`, `teams.update`, `teams.delete` | Admin |

To assign a device over the API, call `devices.update` with `person_id` or
`team_id`.

## Next

- [Create a dynamic group](groups.md#dynamic-groups)
