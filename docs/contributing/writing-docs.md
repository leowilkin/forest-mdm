---
title: Write documentation
description: How the documentation site is built from the markdown in docs/, and the format a page must follow.
sidebar:
  order: 6
  label: Writing docs
---

The documentation site is built from the markdown files in `docs/`. The files
are the source: they read correctly on GitHub, and
[Starlight](https://starlight.astro.build) turns them into the site under
`/docs`. The site project is in `docs-site/`, and the website it sits beside is
in `marketing/`.

## Preview your changes

You need Node.js 24 and pnpm (`corepack enable` provides it).

```sh
cd docs-site
pnpm install --frozen-lockfile
pnpm dev
```

Open the address `pnpm dev` prints. The pages reload when you save a file in
`docs/`.

To build everything the way it is published, run `make site` from the
repository root. The result is in `dist/site`: the website at the top and the
docs in `dist/site/docs`. CI runs the same build.

## Add or change a page

Each page is one `.md` file in a section directory. The directory decides which
part of the sidebar the page appears in.

| Directory | Sidebar section |
|---|---|
| `docs/start/` | Get started |
| `docs/self-hosting/` | Self-hosting |
| `docs/platforms/` | Platforms and enrollment |
| `docs/manage/` | Managing devices |
| `docs/api/` | API and MCP |
| `docs/help/` | Help |
| `docs/contributing/` | Contributing |

A page starts with front matter and has no `# H1` heading, because the title is
shown from the front matter. Start sections at `##`.

```text
---
title: Enroll a Mac
description: One sentence saying what the page helps you do.
sidebar:
  order: 3
---
```

- `sidebar.order` is the position inside the section, lowest first.
  `sidebar.label` is an optional shorter name for the sidebar.
- Name files in lowercase with hyphens. Do not nest directories inside a
  section.
- To add a section, create the directory and add it to `sidebar` in
  `docs-site/astro.config.mjs`.

`docs/ARCHITECTURE.md` is the exception: it keeps its place and its `# H1`,
and appears on the site as the Architecture page in this section.

## Link between pages

Link to the `.md` file with a relative path, and add the heading when it helps:

```text
[dynamic groups](../manage/groups.md#dynamic-groups)
```

The build turns these into site links. It stops with a list of what to fix when
a link points at a file that does not exist or at a heading the page does not
have. Run `pnpm sync` in `docs-site/` to check the links without building.

## Callouts and code

Callouts use `note`, `tip`, `caution` or `danger`, with an optional title:

```text
:::caution[Wiping cannot be undone]
Text of the callout.
:::
```

Name the language of every fenced code block (`sh`, `yaml`, `json`, `http`,
`text`).

## What a page must get right

The rules in `AGENTS.md` apply to documentation as much as to code:

- Say what is true. Describe only what the code does, with the names the
  console and the API use. If a platform cannot do something, say so.
- Use fictional values in every example: `admin@example.test`,
  `forest.example.test`, `SER-0001`.
- Write for the person doing the task: what to do, what they should see, and
  what to do next when it does not work.

When a change to the code changes what a page says, change the page in the same
pull request.
