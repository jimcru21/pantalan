---
name: Pantalan Dashboard
description: The signed-in Dashboard of a self-hosted platform that runs Apps from git on a Node you own.
colors:
  night-water: "#0a141c"
  deck: "#111f2a"
  lamplight: "#e3ebf0"
  fog: "#93a5b2"
  shallows: "#1c2e3c"
  rope-line: "#24384a"
  hairline: "#1b2c3a"
  beacon-blue: "#6aa9f2"
  beacon-ink: "#06121c"
  harbor-blue: "#0e5fb8"
  pier-navy: "#071018"
  pier-navy-light: "#0c1e2b"
  log-ink: "#d6e2ea"
  log-fog: "#8fa5b3"
  signal-green: "#5fd693"
  signal-green-soft: "#12301f"
  flare-red: "#ff9c94"
  flare-red-soft: "#3a1917"
  dusk-violet: "#b9a6ff"
  dusk-violet-soft: "#2a2148"
  lantern-amber: "#f5c66b"
  lantern-amber-soft: "#3a2a0e"
  day-ground: "#eef2f4"
  day-paper: "#ffffff"
  day-ink: "#0f2231"
  day-slate: "#51626f"
  day-shallows: "#e6ebee"
  day-rope-line: "#d5dde2"
  day-green: "#116b3a"
  day-green-soft: "#dff2e6"
  day-red: "#a8231c"
  day-red-soft: "#fbe4e2"
  day-violet: "#5233b0"
  day-violet-soft: "#ece6fb"
  day-amber: "#6f4200"
  day-amber-soft: "#fcefd6"
typography:
  title:
    fontFamily: "Instrument Sans, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "1.25rem"
    fontWeight: 600
    lineHeight: 1.4
  figure:
    fontFamily: "Instrument Sans, system-ui, sans-serif"
    fontSize: "1.125rem"
    fontWeight: 700
    lineHeight: 1.2
    fontFeature: "tnum"
  heading:
    fontFamily: "Instrument Sans, system-ui, sans-serif"
    fontSize: "0.875rem"
    fontWeight: 600
    lineHeight: 1.45
  body:
    fontFamily: "Instrument Sans, system-ui, sans-serif"
    fontSize: "0.875rem"
    fontWeight: 400
    lineHeight: 1.45
    fontFeature: "tnum"
  meta:
    fontFamily: "Instrument Sans, system-ui, sans-serif"
    fontSize: "0.8125rem"
    fontWeight: 400
    lineHeight: 1.45
  label:
    fontFamily: "Instrument Sans, system-ui, sans-serif"
    fontSize: "0.75rem"
    fontWeight: 600
    lineHeight: 1.4
  count:
    fontFamily: "Instrument Sans, system-ui, sans-serif"
    fontSize: "0.6875rem"
    fontWeight: 600
    lineHeight: 1.4
  machine:
    fontFamily: "JetBrains Mono, ui-monospace, SF Mono, Menlo, Consolas, monospace"
    fontSize: "0.92em"
    fontWeight: 400
    lineHeight: 1.45
  log:
    fontFamily: "JetBrains Mono, ui-monospace, monospace"
    fontSize: "0.75rem"
    fontWeight: 400
    lineHeight: 1.55
rounded:
  sm: "7px"
  md: "10px"
  lg: "14px"
  full: "9999px"
spacing:
  hairline-gap: "4px"
  control-y: "8px"
  cell-x: "16px"
  cell-y: "12px"
  section: "20px"
  page: "24px"
  page-phone: "16px"
components:
  button-primary:
    backgroundColor: "{colors.beacon-blue}"
    textColor: "{colors.beacon-ink}"
    typography: "{typography.heading}"
    rounded: "{rounded.sm}"
    padding: "8px 14px"
  button-secondary:
    backgroundColor: "{colors.deck}"
    textColor: "{colors.lamplight}"
    rounded: "{rounded.sm}"
    padding: "8px 14px"
  button-secondary-hover:
    backgroundColor: "{colors.shallows}"
  button-danger:
    backgroundColor: "{colors.deck}"
    textColor: "{colors.flare-red}"
    rounded: "{rounded.sm}"
    padding: "8px 14px"
  button-danger-hover:
    backgroundColor: "{colors.flare-red-soft}"
  button-small:
    backgroundColor: "{colors.deck}"
    textColor: "{colors.lamplight}"
    typography: "{typography.meta}"
    rounded: "{rounded.sm}"
    padding: "4px 10px"
  status-badge:
    textColor: "{colors.signal-green}"
    typography: "{typography.meta}"
  status-badge-large:
    backgroundColor: "{colors.signal-green-soft}"
    textColor: "{colors.signal-green}"
    typography: "{typography.meta}"
    rounded: "{rounded.full}"
    height: "26px"
    padding: "0 10px"
  panel:
    backgroundColor: "{colors.deck}"
    rounded: "{rounded.md}"
  page-band:
    padding: "16px 0 0"
  input:
    backgroundColor: "{colors.deck}"
    textColor: "{colors.lamplight}"
    rounded: "{rounded.sm}"
    padding: "9px 11px"
  sidebar:
    backgroundColor: "{colors.pier-navy}"
    textColor: "#a9bac6"
    width: "220px"
  log:
    backgroundColor: "{colors.pier-navy}"
    textColor: "{colors.log-ink}"
    typography: "{typography.log}"
    padding: "12px 16px"
---

# Design System: Pantalan Dashboard

## Overview

**Creative North Star: "The Harbor Master's Board"**

The Dashboard is the board a harbor master reads at a glance: which boats are in, which are loading, which ran aground. Every App, Deployment and Database has one state, and the board says it first, in the glossary's word, before any detail. The Admin is running other people's sites, often late and alone, so the board is calm when things are fine and plain about failure when they're not. Nothing on it is decoration. Night water, a lit deck, signal colours that mean exactly one thing each.

It is a working tool for one person who also scripts the same work through the API. It favours familiar product patterns (a sidebar, breadcrumbs, tabs, tables) over invention, and spends its character on precision: the state badge, the one header band every page starts with, the line between what a person named and what a machine named, and danger that looks dangerous.

Dark is the default and the base palette. Light applies only when the Admin picks it. The sidebar and the logs stay navy in both themes, so the frame and the terminal feel the same whichever theme the content takes.

**Key Characteristics:**
- State first: the glossary word and a shape-coded dot, larger in a page's header.
- One header band on every page: breadcrumbs, title with state, one meta line, actions, tabs.
- Flat cards resting on their borders; only dialogs are lifted.
- Two typefaces with fixed jobs: Instrument Sans for what people named, JetBrains Mono for what machines named.
- Restrained colour: one blue for action and selection, four signal colours for state, nothing decorative.

## Colors

Night-harbour navies carry the ground and the frame; one beacon blue marks action; four signal colours (green, red, violet, amber) mean live, failed, in progress and warning, and nothing else.

### Primary
- **Beacon Blue** (#6aa9f2 dark, Harbor Blue #0e5fb8 light): the primary button, links, the current tab's underline, focus rings, the Node health sparklines, and a Domain that serves (its dot, wire and toggle on the Domains tab). Routing is wayfinding, not a state: a redirect and a Domain that's off are Fog, dashed, never a signal colour. The light theme's primary is Harbor Blue, which is also the sidebar's logo tile and unseen-count chip in both themes.

### Signal (status tones)
Each has a text colour and a soft tint, in both themes.
- **Signal Green** (#5fd693 / #116b3a on #12301f / #dff2e6): Live, Running, Done, a healthy disk meter.
- **Flare Red** (#ff9c94 / #a8231c on #3a1917 / #fbe4e2): Failed, errors, and the danger button.
- **Dusk Violet** (#b9a6ff / #5233b0 on #2a2148 / #ece6fb): Queued, Building, Starting, Deploying, Backing up, Restoring.
- **Lantern Amber** (#f5c66b / #6f4200 on #3a2a0e / #fcefd6): needs attention. A Node that isn't ok, a memory or disk meter at 90% or more (what makes a Node Warning), a Certificate from Let's Encrypt staging (browsers warn on it), and the frame of the Overview's "Needs attention" block, which gathers everything waiting on the Admin. Each row in that block still shows its own state in its own badge, so a failed deploy there is red.

### Neutral
- **Night Water** (#0a141c) / **Day Ground** (#eef2f4): the page ground behind the cards.
- **Deck** (#111f2a) / **Day Paper** (#ffffff): cards, dialogs, inputs, secondary buttons.
- **Shallows** (#1c2e3c) / (#e6ebee): table header rows, hovered rows and buttons, count chips, the idle badge tint.
- **Lamplight** (#e3ebf0) / **Day Ink** (#0f2231): text.
- **Fog** (#93a5b2) / **Day Slate** (#51626f): secondary text, labels, terms in a meta line, idle states.
- **Rope Line** (#24384a) / (#d5dde2): borders of cards, inputs and buttons. **Hairline** (#1b2c3a) / (#e6ebee): row dividers inside a card.
- **Pier Navy** (#071018; #0c1e2b in light): the sidebar and the logs. Log text is #d6e2ea, muted log text #8fa5b3.

### Named Rules
**The One Meaning Rule.** A signal colour means its state and only that state. Green is never decoration, and red is never a brand accent.

**The Navy Frame Rule.** The sidebar and the logs are navy in both themes. Theme tokens that change with the theme (`--destructive`, `--muted-foreground`) never colour text on the navy; the log has its own `--log-*` tokens.

## Typography

**Body Font:** Instrument Sans (self-hosted variable woff2, 400 to 700; fallback system-ui). One workhorse sans for headings, labels, buttons and data.
**Machine Font:** JetBrains Mono (self-hosted variable woff2; fallback ui-monospace). Only for what a machine named.

Numbers use tabular figures everywhere (set on the body), so columns of times, sizes and counts line up.

### Hierarchy
- **Title** (600, 20px, 1.4): a page's `h1` in its header band. One per page.
- **Figure** (700, 18px, 1.2): a Node health reading (4%, 327.2 GiB).
- **Heading** (600, 14px): a panel's title, a dialog's title, the App name in a table.
- **Body** (400, 14px, 1.45): everything else that reads.
- **Meta** (400, 13px): breadcrumbs, the header's meta line, table cells, hints, alerts, status badges.
- **Label** (600, 12px): table column headings, on the Shallows header row.
- **Count** (600, 11px): the counts on tabs and the sidebar's unseen chip.
- **Machine** (JetBrains Mono, 0.92em of the text around it): hostnames, refs, digests, ports, images, IDs, container names, internal names.
- **Log** (JetBrains Mono, 12px, 1.55): the App, Deployment and Database Logs.

### Named Rules
**The Mono Means Machine Rule.** JetBrains Mono for anything a machine named: hostnames, refs, digests, ports, images, IDs, container and internal names. Instrument Sans for anything a person named: Apps, Projects, Databases, headings. A Revision always reads `ref @ digest`.

**The Fixed Scale Rule.** Sizes come from the rem scale above. No fluid type and no sizes between steps.

## Layout

The floating sidebar has a 12px viewport inset on desktop and a 4px inset below 640px. Its grid column is 232px, or 64px for the icon rail when collapsed or on a phone. Keep the Pantalan identity and collapse toggle in the sidebar and navigation in one column. The 48px Notifications bar aligns with the sidebar at the top and with the page content at the sides. It carries no page information.

Every page starts with its header on the page background, then content. The Notifications bar, title and content share a 24px side gutter (16px on a phone). Use 16px top padding in the header; tabs sit below the title and metadata. Keep 20px between content panels.

The meta line holds up to a handful of facts, each a muted term and a value in ink, 20px apart. Short live figures (memory with a meter, CPU) belong there, not in a panel of their own.

The Overview's Node health is a strip of tiles that fills the width (each at least 168px, wrapping on narrow screens), above a full-width Apps table. Tables scroll sideways inside their card rather than squeezing columns. Long machine names truncate with an ellipsis and keep the full value in a tooltip.

Density is product density: 8px vertical padding in table cells, 12px in panel headers.

## Elevation & Depth

Flat by default. Cards rest on a 1px Rope Line border with no shadow (`--card-shadow` is a transparent shadow so focus rings still draw). Depth comes from tone: Night Water ground, Deck cards, Shallows header rows.

**Shadow Vocabulary**
- **Dialog** (`0 16px 40px rgb(0 0 0 / 0.55)` dark, `0 16px 40px rgb(0 0 0 / 0.22)` light): dialogs and the sign-out error toast, the only things above the page.

**The Resting Card Rule.** A card never casts a shadow. If something must look lifted, it is a dialog.

## Shapes

Three radii: 7px for controls (buttons, inputs, badges' meter, sidebar entries), 10px for cards and panels, 14px for large surfaces (sign-in, the Domains map). Full rounding only for the large status badge, count chips, meters and toggles. Corners are gentle; nothing is sharp and nothing is a pill except those.

## Components

### Status badge
*The board's word for a thing's state.* The glossary label after an 8px dot, both in the status colour, at Meta size and weight 500. The dot is filled for settled states (Live, Running, Failed, Done) and a ring for idle ones (Stopped, Superseded, Not deployed), so the shape still tells them apart without colour. An in-progress state shows a spinner in place of the dot. In a page header it is the large badge: 26px tall, fully rounded, on the status's soft tint. In tables and cards it is the plain badge, with no tint. A Domain's Certificate uses the plain badge too: Getting Certificate (violet, with a spinner), HTTPS until a date (green, or amber from Let's Encrypt staging) and Certificate failed (red). Code: `pillClass`, `AppStatus`, `DeploymentStatus`, `DatabaseState` (`web/app/src/apps/DeploymentStatus.tsx`).

### Buttons
*Familiar and quiet, except when they take something down.*
- **Primary**: Beacon Blue ground, dark ink, weight 600, 7px radius, 8px by 14px padding. One per header (Deploy, Add, Save). Hover brightens by 10%.
- **Secondary**: Deck ground, Rope Line border, ink text, weight 500. Hover fills with Shallows.
- **Danger**: Deck ground, red text, a red border at 40%, hover fills with the red soft tint. For Stop and Delete openers (App, Database, Project, Backup, GitHub Connection). Stop carries a square icon and is set apart from Restart and the primary by a 1px vertical rule.
- **Small** and **Danger small**: the same at Meta size, 4px by 10px padding, for actions inside a panel.
- **Confirm in a dialog**: a primary button on the red ground ("Stop App", "Delete").
- **Disabled**: 60% opacity (70% for primary), default cursor. **Pending**: a spinner before the label.
- **Focus**: the primary shows a 3px ring in the ring colour at 50%; the others keep the outline every element gets, in the ring colour at 50%.

### Page header band
The page's frame (`web/app/src/shell/Page.tsx`). Breadcrumbs at Meta in Fog, the title, the large status badge beside it, actions at the end of the title row, the meta line under it, tabs along the bottom. Every page uses it, the Overview included.

### Tabs
Links along the band's bottom edge, each its own address. Weight 500 in Fog, the current one in ink with a 2px Beacon Blue underline. A count chip (Count size, Shallows) follows the label.

### Panel
A titled region (`Panel`): Deck card, 10px radius, a header row with the title at Heading size and an optional action link at its end, divided by a border. For a log, a table or a form, not for two or three facts.

### Table
Column headings at Label size in Fog on a Shallows row. Cells at Meta, 8px by 16px, separated by Hairlines, no wrap. Numeric columns align right. Machine values use the Machine face.

### Inputs
Deck ground, Rope Line border, 7px radius, 9px by 11px padding. Focus turns the border Beacon Blue with a 3px soft ring. Invalid turns the border red. The error sits beside the field, and every typed value is kept.

### Sidebar
Pier Navy in both themes. Entries are 7px-rounded rows with an 18px icon and a label. The footer holds Dashboard connection status alongside settings, theme, sign-out, and release information.

### Log
The terminal: Pier Navy, JetBrains Mono at 12px, 16px padding, scrolls and stays pinned to the end. Muted log lines (omitted output, the end message) use Log Fog.

### Meter
A 6px (inline) or 8px (Node health) fully rounded track on Shallows with a Signal Green fill; a memory or disk meter turns amber at 90% or more: nearly full needs attention, it hasn't failed. A CPU meter stays green: CPU never makes a Node Warning, and amber means Warning. `role="meter"` with its value, or `aria-hidden` under a figure that already says it (the Nodes table).

## Do's and Don'ts

### Do:
- **Do** say a state with the status badge and the glossary's word, large in the page header and plain in rows.
- **Do** keep branding and the collapse toggle in the floating sidebar. Align the inset Notifications bar with the sidebar at the top; page information starts below in the `Page` header band.
- **Do** use the danger button for anything that stops or deletes, and keep Stop set apart from Restart by the rule.
- **Do** set hostnames, refs, digests, ports, images and IDs in JetBrains Mono at 0.92em, and names people chose in Instrument Sans.
- **Do** keep cards flat on a 1px border at 10px radius; lift only dialogs (`0 16px 40px`).
- **Do** keep the sidebar and the logs Pier Navy in both themes, and colour log text only with the `--log-*` tokens.
- **Do** truncate long machine names with an ellipsis and keep the full value in a tooltip.

### Don't:
- **Don't** use a signal colour for anything but its state: no green highlights, no red accents, no violet decoration.
- **Don't** put page titles, facts, or actions in the Dashboard top bar, or add a second page header style.
- **Don't** put two or three numbers in a titled panel of their own.
- **Don't** make Stop or Delete look like Restart or Rename.
- **Don't** set a person-chosen name in monospace, or a machine name in the sans.
- **Don't** give a resting card a shadow, or a status badge a tint outside a page header.
- **Don't** use type sizes between the scale's steps, or fluid type.
