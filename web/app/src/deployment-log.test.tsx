import { act, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { DeploymentBuilding, DeploymentFailed, DeploymentLive } from "@/api/generated/domain";
import { DeploymentLogDeleted, StreamDone, StreamOmitted } from "@/api/generated/httpapi";
import { deploymentsServer } from "@/test/deployment-fixtures";
import { aDeployment, anApp } from "@/test/fixtures";
import { scrollLog, sizeLog } from "@/test/log-scroll";
import { json, type FakeEventSource } from "@/test/network";
import { renderApp } from "@/test/render";

const app = anApp({ id: "app7", name: "shop" });
const building = aDeployment({
  id: "dep-9",
  app_id: "app7",
  status: DeploymentBuilding,
  commit: "",
  image: "",
  finished_at: undefined,
});
const page = "/apps/app7/deployments/dep-9";
const logURL = "/api/v1/apps/app7/deployments/dep-9/log/stream";

// The Deployment page of `building`, and the log stream it opened.
async function openLog() {
  const server = deploymentsServer(app, [building]); // also what the App's page reads
  const view = renderApp(page, { api: server.api });
  const log = await screen.findByRole("log", { name: "Deployment Log" });
  const stream = view.eventSources.latest(logURL);
  if (!stream) throw new Error(`no stream opened on ${logURL}`);
  act(() => stream.open());
  return { ...view, server, log, stream };
}

// Sends one chunk of the log, as the server does: its id is the byte
// offset after it.
let offset = 0;
function send(stream: FakeEventSource, text: string) {
  offset += new TextEncoder().encode(text).length;
  act(() => stream.emit(text, { id: String(offset) }));
}

function sizeToOutput(log: HTMLElement) {
  sizeLog(log, () => 10 * (log.textContent ?? "").split("\n").length);
}

describe("the Deployment Log", () => {
  it("streams onto a running Deployment's page as it's written", async () => {
    const { log, stream } = await openLog();

    send(stream, "==> fetching https://github.com/example/hello.git at main\n");
    send(stream, "==> building pantalan/app7:dep-9\n");

    expect(log).toHaveTextContent(/fetching .* at main\s*==> building pantalan\/app7:dep-9/);
    send(stream, "step 1/2: FROM alpine\n");
    expect(log.textContent).toContain("==> building pantalan/app7:dep-9\nstep 1/2: FROM alpine\n");
    expect(stream.readyState).toBe(stream.OPEN);
  });

  it("follows new lines again after jumping while the stream is open", async () => {
    const { user, log, stream } = await openLog();
    sizeToOutput(log);
    send(stream, "compiling dependency\n".repeat(30));
    scrollLog(log, 50);
    send(stream, "linked binary\n");
    expect(log).not.toHaveTextContent("linked binary");

    await user.click(within(logRegion()).getByRole("button", { name: "Jump to latest" }));
    expect(log).toHaveTextContent("linked binary");
    send(stream, "pushed image\n");
    expect(log).toHaveTextContent("pushed image");
    expect(log.scrollTop).toBe(log.scrollHeight);
  });

  it("closes the stream at done, with the whole log on screen", async () => {
    const { log, stream } = await openLog();

    send(stream, "==> deployment failed: build: exit status 1\n");
    act(() => stream.emit(DeploymentFailed, { type: StreamDone }));

    expect(stream.readyState).toBe(stream.CLOSED);
    expect(log).toHaveTextContent("==> deployment failed: build: exit status 1");
    expect(
      within(screen.getByRole("region", { name: "Deployment Log" })).getByText("End of the log."),
    ).toBeInTheDocument();
  });

  it("starts with an omission line when the server skipped earlier output", async () => {
    const { log, stream } = await openLog();

    act(() => stream.emit("2400000", { type: StreamOmitted, id: "2400000" }));
    send(stream, "build line 131072\n");

    expect(within(log).getByText("Earlier output omitted")).toBeInTheDocument();
    expect(log).toHaveTextContent("build line 131072");
  });

  it("keeps only the last 256 KiB on screen, with the omission line", async () => {
    const { log, stream } = await openLog();
    const line = (i: number) => `build line ${String(i).padStart(6, "0")}\n`; // 18 bytes
    const lines = (from: number, to: number) =>
      Array.from({ length: to - from }, (_, i) => line(from + i)).join("");

    send(stream, lines(0, 10_000)); // 180 kB
    expect(within(log).queryByText("Earlier output omitted")).not.toBeInTheDocument();
    send(stream, lines(10_000, 20_000)); // 360 kB in all

    expect(within(log).getByText("Earlier output omitted")).toBeInTheDocument();
    const shown = log.textContent ?? "";
    expect(shown.length).toBeLessThanOrEqual(256 * 1024 + "Earlier output omitted".length);
    expect(shown).not.toContain(line(0));
    expect(shown).toContain(line(19_999));
    expect(shown).toMatch(/omitted\s*build line \d{6}\n/); // from a line's start
  });

  it("follows on open and keeps paused output until the Admin jumps to the final lines", async () => {
    const { user, log, stream } = await openLog();
    sizeToOutput(log);

    const build = "compiling dependency\n".repeat(30);
    send(stream, build);
    expect(log.scrollTop).toBe(log.scrollHeight);
    scrollLog(log, 50);

    const region = within(logRegion());
    const paused = region.getByText("Auto-scroll paused");
    const jump = region.getByRole("button", { name: "Jump to latest" });
    expect(log).not.toContainElement(paused);
    expect(log).not.toContainElement(jump);

    send(stream, "writing build artifact\n".repeat(13_000) + "==> live at example.test\n");
    scrollLog(log, log.scrollHeight - log.clientHeight);
    expect(log.textContent).toBe(build);
    expect(paused).toBeVisible();

    act(() => stream.emit(DeploymentLive, { type: StreamDone }));
    const ending = region.getByText("End of the log.");
    expect(ending).toBeVisible();
    expect(log).not.toContainElement(ending);
    expect(log.textContent).toBe(build);

    await user.click(jump);
    expect(log).toHaveFocus();
    expect(log.scrollTop).toBe(log.scrollHeight);
    expect(log).not.toHaveTextContent("compiling dependency");
    expect(log).toHaveTextContent("==> live at example.test");
    expect(within(log).getByText("Earlier output omitted")).toBeVisible();
    expect(paused).not.toBeInTheDocument();

    scrollLog(log, 50);
    expect(log.scrollTop).toBe(50);
    expect(region.queryByText("Auto-scroll paused")).not.toBeInTheDocument();
  });

  it.each([
    {
      end: "completion",
      finish: (stream: FakeEventSource) => stream.emit(DeploymentLive, { type: StreamDone }),
      message: "End of the log.",
    },
    {
      end: "refusal",
      finish: (stream: FakeEventSource) => stream.fail({ closed: true }),
      message: "The server refused this log stream. Reload to try again.",
    },
  ])("does not pause after $end even before it is rendered", async ({ finish, message }) => {
    const { log, stream } = await openLog();
    sizeToOutput(log);
    send(stream, "compiling dependency\n".repeat(30));

    const frame = Promise.withResolvers<FrameRequestCallback>();
    const requestFrame = vi.spyOn(window, "requestAnimationFrame").mockImplementation((notify) => {
      frame.resolve(notify);
      return 1;
    });
    try {
      act(() => finish(stream));
      const notify = await frame.promise;

      const region = within(logRegion());
      expect(region.queryByText(message)).not.toBeInTheDocument();
      scrollLog(log, 50);
      expect(log.scrollTop).toBe(50);
      expect(region.queryByRole("button", { name: "Jump to latest" })).not.toBeInTheDocument();

      act(() => notify(0));
      expect(region.getByText(message)).toBeVisible();
      expect(region.queryByRole("button", { name: "Jump to latest" })).not.toBeInTheDocument();
    } finally {
      requestFrame.mockRestore();
    }
  });

  it("pauses the displayed text and omission notice, not unrendered output", async () => {
    const { user, log, stream } = await openLog();
    sizeToOutput(log);
    const visible = "compiling dependency\n".repeat(30);
    send(stream, visible);

    // The omission is in the stream before the frame that renders it.
    stream.addEventListener(StreamOmitted, () => scrollLog(log, 50), { once: true });
    act(() => stream.emit("2400000", { type: StreamOmitted, id: "2400000" }));
    send(stream, "new retained line\n");

    expect(log.textContent).toBe(visible);
    await user.click(within(logRegion()).getByRole("button", { name: "Jump to latest" }));
    expect(log).toHaveTextContent("new retained line");
    expect(within(log).getByText("Earlier output omitted")).toBeVisible();
  });

  it("links to the whole log as plain text", async () => {
    await openLog();

    const link = screen.getByRole("link", { name: "Full log as plain text" });

    expect(link).toHaveAttribute("href", "/api/v1/apps/app7/deployments/dep-9/log");
  });

  it("keeps streaming while the Admin is away and returns to the latest output unpaused", async () => {
    const { user, log, stream, eventSources } = await openLog();
    sizeToOutput(log);
    send(stream, "compiling dependency\n".repeat(30));
    scrollLog(log, 50);
    expect(screen.getByText("Auto-scroll paused")).toBeVisible();

    await user.click(screen.getByRole("link", { name: "shop" })); // up to the App
    await screen.findByRole("heading", { level: 1, name: "shop" });
    send(stream, "linked binary\n"); // while away
    expect(stream.readyState).toBe(stream.OPEN);
    window.history.back();
    const back = await screen.findByRole("log", { name: "Deployment Log" });

    expect(back.textContent).toContain("compiling dependency\nlinked binary\n");
    expect(back.textContent?.match(/linked binary/g)).toHaveLength(1);
    expect(screen.queryByText("Auto-scroll paused")).not.toBeInTheDocument();
    send(stream, "pushed image\n");
    expect(back).toHaveTextContent("pushed image");
    expect(eventSources.instances.filter((s) => s.url.endsWith(logURL))).toHaveLength(1);
  });

  it("keeps what it has through a dropped connection while the browser reconnects", async () => {
    const { log, stream } = await openLog();
    send(stream, "line 1\n");

    act(() => stream.fail()); // the browser retries, with Last-Event-ID
    act(() => stream.open());
    send(stream, "line 2\n");

    expect(log.textContent).toContain("line 1\nline 2\n");
    expect(screen.queryByText(/Signed out/)).not.toBeInTheDocument();
  });

  // An EventSource can't read the status of a refused reconnect, so the
  // page asks the server whether the session is still live.
  it("ends for good, saying so, when a reconnect is refused as signed out", async () => {
    const { log, stream, server } = await openLog();
    send(stream, "line 1\n");
    server.api["GET /api/v1/sessions/current"] = () =>
      json({ error: "not signed in" }, { status: 401 });

    act(() => stream.fail({ closed: true })); // the reconnect got 401

    expect(await within(logRegion()).findByRole("status")).toHaveTextContent(
      "Signed out, reload to sign in.",
    );
    expect(log).toHaveTextContent("line 1"); // what it had stays
  });

  it("shows a refused connection without losing the paused output", async () => {
    const { user, log, stream } = await openLog();
    sizeToOutput(log);
    const build = "compiling dependency\n".repeat(30);
    send(stream, build);
    scrollLog(log, 50);
    send(stream, "last build output\n");

    act(() => stream.fail({ closed: true }));

    const region = within(logRegion());
    const refusal = await region.findByRole("status");
    expect(refusal).toHaveTextContent("The server refused this log stream. Reload to try again.");
    expect(log).not.toContainElement(refusal);
    expect(log.textContent).toBe(build);

    await user.click(region.getByRole("button", { name: "Jump to latest" }));
    expect(log).toHaveTextContent("last build output");
    expect(refusal).toBeVisible();
  });

  it("says the server can't be reached when the session check fails too", async () => {
    const { stream, server } = await openLog();
    server.api["GET /api/v1/sessions/current"] = () => Promise.reject(new TypeError("offline"));

    act(() => stream.fail({ closed: true }));

    expect(await within(logRegion()).findByRole("status")).toHaveTextContent(
      "Can't reach Pantalan to check the session. Reload to try again.",
    );
  });

  it("says the Deployment was deleted when the server ends the log that way", async () => {
    const { log, stream } = await openLog();
    send(stream, "line 1\n");

    act(() => stream.emit(DeploymentLogDeleted, { type: StreamDone }));

    const region = within(logRegion());
    const ending = region.getByText("The Deployment was deleted with its App.");
    expect(log).not.toContainElement(ending);
    expect(region.queryByText("End of the log.")).not.toBeInTheDocument();
    expect(stream.readyState).toBe(stream.CLOSED);
  });
});

function logRegion() {
  return screen.getByRole("region", { name: "Deployment Log" });
}
