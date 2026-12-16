import { render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it } from "vitest";
import { StreamsProvider, useLogStream } from "@/api/streams";
import { stubEventSource } from "@/test/network";

declare global {
  var IS_REACT_ACT_ENVIRONMENT: boolean | undefined;
}

// As in the browser, where each message is its own task and React renders
// between them: inside act() it would batch them all and hide the cost.
beforeEach(() => {
  globalThis.IS_REACT_ACT_ENVIRONMENT = false;
});
afterEach(() => {
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
});

it("renders a backlog of log lines once, not once a line", async () => {
  const EventSource = stubEventSource();
  let renders = 0;
  function Log() {
    renders++;
    return <pre data-testid="log">{useLogStream("/log/stream").text}</pre>;
  }
  render(
    <StreamsProvider>
      <Log />
    </StreamsProvider>,
  );
  const before = renders;

  await EventSource.latest("/log/stream")!.burst(
    Array.from({ length: 200 }, (_, i) => `line ${i}\n`),
  );

  expect(await screen.findByTestId("log")).toHaveTextContent("line 199");
  expect(renders - before).toBeLessThanOrEqual(2);
});
