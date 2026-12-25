import "@testing-library/jest-dom/vitest";
import { cleanup } from "@testing-library/react";
import { afterEach, expect, vi } from "vitest";
import { takeUnhandled } from "./network";

// jsdom has <dialog> but none of its methods. This is the part of the
// browser's behaviour the app relies on: showModal opens it, close closes
// it and fires "close", and Escape inside it fires "cancel" and closes it.
if (!HTMLDialogElement.prototype.showModal) {
  HTMLDialogElement.prototype.showModal = function (this: HTMLDialogElement) {
    if (this.open) return;
    this.open = true;
    this.addEventListener("keydown", closeOnEscape);
  };
  HTMLDialogElement.prototype.close = function (this: HTMLDialogElement, returnValue?: string) {
    if (!this.open) return;
    this.open = false;
    this.removeEventListener("keydown", closeOnEscape);
    if (returnValue !== undefined) this.returnValue = returnValue;
    this.dispatchEvent(new Event("close"));
  };
}

declare global {
  var __UI_SDK_STRICT__: boolean | undefined;
}
// UI SDK's development warnings fail the test.
globalThis.__UI_SDK_STRICT__ = true;

// jsdom does not measure layout; browser checks cover resize-driven geometry.
globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
};

// UI SDK's popups use the Popover API and wait on animations, neither of
// which jsdom has (the UI SDK testing guide's stubs).
HTMLElement.prototype.showPopover = function () {};
HTMLElement.prototype.hidePopover = function () {};
Element.prototype.getAnimations = () => [];
// jsdom hides [popover] but can't show one, so open popups would read as hidden.
const popoverShown = new CSSStyleSheet();
popoverShown.replaceSync("[popover] { display: block !important }");
document.adoptedStyleSheets = [popoverShown];
// As in index.html: UI SDK adds its CSS as constructed style sheets, not a
// <style> element the CSP would block.
const cspNonce = document.createElement("meta");
cspNonce.setAttribute("property", "csp-nonce");
document.head.append(cspNonce);

function closeOnEscape(this: HTMLDialogElement, event: KeyboardEvent) {
  if (event.key !== "Escape") return;
  if (this.dispatchEvent(new Event("cancel", { cancelable: true }))) this.close();
}

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  window.localStorage.clear();
  delete document.documentElement.dataset.theme;
  expect(takeUnhandled(), "requests no test handler answered").toEqual([]);
});
