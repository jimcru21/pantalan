import { describe, expect, it } from "vitest";
import { rowsOf } from "@/apps/canvas-layout";

// Apps in creation order, each with the IDs of the Apps it links to.
const app = (id: string, ...links: string[]) => ({ id, links });

describe("the Project canvas's rows", () => {
  it("puts Apps with no incoming Link in the top row, in creation order", () => {
    expect(rowsOf([app("a"), app("b"), app("c")])).toEqual([["a", "b", "c"]]);
  });

  it("puts an App one row below the lowest App that links to it", () => {
    // web -> api -> db, and web -> db too: db goes below api, not beside it.
    expect(rowsOf([app("db"), app("web", "api", "db"), app("api", "db"), app("lone")])).toEqual([
      ["web", "lone"],
      ["api"],
      ["db"],
    ]);
  });

  it("breaks a cycle by keeping its Apps in creation order", () => {
    expect(rowsOf([app("a", "b"), app("b", "a")])).toEqual([["a"], ["b"]]);
    expect(rowsOf([app("x", "y"), app("y", "z"), app("z", "x")])).toEqual([["x"], ["y"], ["z"]]);
    // d reaches the cycle at c, created after b: b still sits above c.
    expect(rowsOf([app("d", "c"), app("b", "c"), app("c", "b")])).toEqual([["d", "b"], ["c"]]);
  });

  it("ignores a Link to an App that isn't on the canvas", () => {
    expect(rowsOf([app("a", "gone")])).toEqual([["a"]]);
  });
});
