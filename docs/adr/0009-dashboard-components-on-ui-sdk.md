---
status: accepted
---

# The Dashboard's components sit on UI SDK, under the Harbor tokens

The Dashboard's shadcn/ui components are built on UI SDK (`@ui-sdk/react`) instead of Radix, with the `ui-sdk-mira` style from shadcn preset `b1LNhALTkG` (issue #225). Only the preset's component base and style are taken: the Harbor tokens of spec #179 (the dark default with the `data-theme` light toggle, the status tones, the 7/10/14 px radii, Instrument Sans and JetBrains Mono) stay the one source of colour, shape and type. UI SDK is a `0.1.0-beta` library, and that risk is accepted so new components come from one current base rather than two.

## Considered Options

- **Stay on Radix.** Stable and already in use, but the preset and the components it adds target UI SDK, and keeping both would mean two component libraries.
- **Take the preset whole** (its mist palette, emerald primary, 0.45rem radius, Inter and Figtree). Rejected: it replaces Harbor weeks after it was designed, and the CLI writes the preset's light palette into Harbor's dark `:root`, so the default theme turns white.

## Consequences

- UI SDK writes its own CSS through constructable stylesheets (`adoptedStyleSheets`), which `style-src 'self'` allows. It does so only when the page carries `<meta property="csp-nonce">` without a nonce, as `index.html` does; without the tag it adds a `<style>` element. Browsers without them (Safari before 16.4) fall back to a `<style>` element, which the CSP blocks. We accept that rather than add a `csp-nonce` to the CSP; the Playwright smoke tests run in Chromium.
- `radix-ui` is removed. Components are added and changed only through the shadcn CLI on the UI SDK base (`shadcn add`), not hand-written on raw primitives or another base. They come from UI SDK in the mira style and must use the Harbor tokens, not add their own palette.
- What `shadcn init` adds is held to the repo's conventions: exact version pins, lucide icons, the existing `cn`, and no shadcn CLI among the runtime dependencies (ADR 0003: a runtime npm dependency needs a stated reason).
