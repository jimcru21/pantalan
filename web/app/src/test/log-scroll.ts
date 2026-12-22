import { fireEvent } from "@testing-library/react";

// jsdom does not lay out the log; Chromium covers actual scrolling.
export function sizeLog(log: HTMLElement, scrollHeight: () => number = () => 500) {
  Object.defineProperties(log, {
    clientHeight: { configurable: true, value: 100 },
    scrollHeight: { configurable: true, get: scrollHeight },
  });
}

export function scrollLog(log: HTMLElement, top: number) {
  if (!Object.hasOwn(log, "scrollHeight")) sizeLog(log);
  log.scrollTop = top;
  fireEvent.scroll(log);
}
