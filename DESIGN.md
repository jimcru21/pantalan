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
  button-danger-confirm:
    backgroundColor: "{colors.flare-red}"
    textColor: "{colors.beacon-ink}"
    typography: "{typography.heading}"
    rounded: "{rounded.sm}"
    padding: "8px 14px"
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
    rounded: "{rounded.lg}"
  log:
    backgroundColor: "{colors.pier-navy}"
    textColor: "{colors.log-ink}"
    typography: "{typography.log}"
    padding: "12px 16px"
---

# Design System: Pantalan Dashboard

<!-- impeccable:design-map -->
Name: Pantalan Dashboard
Colors: primary: beacon-blue #6aa9f2; secondary: signal-green #5fd693; neutral: night-water #0a141c; primary: harbor-blue #0e5fb8; secondary: flare-red #ff9c94; secondary: dusk-violet #b9a6ff (+3 more in the sidecar)
Fonts: Instrument Sans (title, figure, heading, body, meta, label, count); JetBrains Mono (machine, log)
Type sizes: title 1.25rem, figure 1.125rem, heading 0.875rem, body 0.875rem, meta 0.8125rem, label 0.75rem, count 0.6875rem, machine 0.92em, log 0.75rem
Spacing: hairline-gap 4px, control-y 8px, cell-x 16px, cell-y 12px, section 20px, page 24px, page-phone 16px
Radius: sm 7px, md 10px, lg 14px, full 9999px
North Star: "The Harbor Master's Board"
Rules:
- The One Meaning Rule. A signal colour means its state and only that state.
- The Navy Frame Rule. The sidebar and the logs are navy in both themes.
- The Mono Means Machine Rule. JetBrains Mono for anything a machine named: hostnames, refs, digests, ports, images, IDs, container and internal names.
- The Fixed Scale Rule. Sizes come from the rem scale above.
- The Resting Card Rule. A card never casts a shadow.
Elevation:
- Dialog: 0 16px 40px rgb(0 0 0 / 0.55)
Don't:
- Don't use a signal colour for anything but its state: no green highlights, no red accents, no violet decoration.
- Don't put page titles, facts, or actions in the Dashboard top bar, or add a second page header style.
- Don't put two or three numbers in a titled panel of their own.
- Don't make Stop or Delete look like Restart or Rename.
- Don't set a person-chosen name in monospace, or a machine name in the sans.
- Don't give a resting card a shadow, or a status badge a tint outside a page header.
- Don't use type sizes between the scale's steps, or fluid type.
Do:
- Do say a state with the status badge and the glossary's word, large in the page header and plain in rows.
- Do keep branding and the collapse toggle in the floating sidebar. Align the inset Notifications bar with the sidebar at the top; page information starts below in the `Page` header band.
- Do use the danger button for anything that stops or deletes, and keep Stop set apart from Restart by the rule. When it opens a dialog, the dialog's confirm is the solid danger-confirm button (`buttonClass.dangerConfirm`): outlined opens, solid commits.
- Do set hostnames, refs, digests, ports, images and IDs in JetBrains Mono at 0.92em, and names people chose in Instrument Sans.
- Do keep cards flat on a 1px border at 10px radius; lift only dialogs (`0 16px 40px`).
- Do keep the sidebar and the logs Pier Navy in both themes, and colour log text only with the `--log-*` tokens.
- (+1 more)
Components (17): Status badge, Buttons, Page header band, Tabs, Panel, Table, Inputs, Sidebar, Log, Meter, Primary Button, Secondary Button, Danger Button, Status Badge, Status Badge, header, Input, Sidebar Entry
Map: web/app/src/apps/DeploymentStatus.tsx
Map: web/app/src/shell/Page.tsx
Full: .impeccable/design-full.md (read a section when you need its detail)

## Dashboard Shell Reference

[ShadCN Admin demo](https://shadcn-admin.netlify.app/) · [Source](https://github.com/satnaing/shadcn-admin)

Use the floating sidebar’s inset, rounded frame and single-column navigation as a layout reference. Place the page title and actions directly on the page background, below the Notifications bar and above the content. Align the bar, title and content on one shared gutter. Keep Pantalan’s light and dark palettes, Pier Navy sidebar, and existing components; do not copy the reference theme or dependencies.

For sign-in, keep a centered, single-column card with Pantalan and the theme switch above it. Keep the Node identity with the form heading and the certificate and password guidance beneath the form.
