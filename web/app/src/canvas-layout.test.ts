import { describe, expect, it } from "vitest";
import { columnsOf } from "@/apps/canvas-layout";

// Apps in creation order, each with the IDs of the Apps it links to.
const app = (id: string, ...links: string[]) => ({ id, links });

describe("the Project canvas's columns", () => {
  it("puts Apps with no incoming Link in the left column, in creation order", () => {
    expect(columnsOf([app("a"), app("b"), app("c")])).toEqual([["a", "b", "c"]]);
  });

  it("puts an App one column right of the rightmost App that links to it", () => {
    // web -> api -> db, and web -> db too: db goes right of api, not beside it.
    expect(columnsOf([app("db"), app("web", "api", "db"), app("api", "db"), app("lone")])).toEqual([
      ["web", "lone"],
      ["api"],
      ["db"],
    ]);
  });

  it("lays out a cycle by keeping its Apps in creation order, left to right", () => {
    expect(columnsOf([app("a", "b"), app("b", "a")])).toEqual([["a"], ["b"]]);
    expect(columnsOf([app("x", "y"), app("y", "z"), app("z", "x")])).toEqual([["x"], ["y"], ["z"]]);
    // d reaches the cycle at c, created after b: b still sits left of c.
    expect(columnsOf([app("d", "c"), app("b", "c"), app("c", "b")])).toEqual([["d", "b"], ["c"]]);
  });

  it("ignores a Link to an App that isn't on the canvas", () => {
    expect(columnsOf([app("a", "gone")])).toEqual([["a"]]);
  });
});
