import { describe, expect, it } from "vitest";
import { diff, duration, field, fromLine, not, num, remove, rename, reorder, show, splice, text, toLine } from "./lang";
import type { Expr } from "./types";

const count: Expr = { op: "agg", agg: { fn: "count", stream: "login", by: ["user"], where: not(field("success")), window: 600 } };

describe("expressions", () => {
  const cases: [Expr, string][] = [
    [{ op: ">=", args: [count, num(5)] }, "count(login by user where not success, 10m) >= 5"],
    [{ op: "and", args: [{ op: "or", args: [field("a"), field("b")] }, field("c")] }, "(a or b) and c"],
    [not({ op: "in", args: [field("x"), { op: "items", args: [text('q"')] }] }), 'x not in ["q\\""]'],
    [{ op: "-", args: [field("x"), { op: "-", args: [field("y"), num(0)] }] }, "x - (y - 0)"],
  ];
  it.each(cases)("shows %#", (e, want) => expect(show(e)).toBe(want));

  it("survives the trip through the editor", () => {
    for (const e of [...cases.map(([e]) => e).slice(0, 3), not(field("a")), not({ op: "got", text: "lock" }), { op: "call", text: "has", args: [field("a")] }, { op: "call", text: "contains", args: [field("a"), text("b")] }]) {
      const line = toLine(e);
      expect(line.kind).not.toBe("formula");
      if (line.kind !== "formula") expect(show(fromLine(line))).toBe(show(e));
    }
    expect(toLine(not({ op: "=", args: [field("a"), num(1)] }))).toEqual({ kind: "formula", text: "not a = 1" });
  });
});

describe("text", () => {
  it("counts bytes", () => expect(splice("# ü\nabc d", { start: 5, end: 8 }, "x")).toBe("# ü\nx d"));
  it("removes a declaration", () => expect(remove("a\n\nbbb\n\nc", { start: 3, end: 6 })).toBe("a\n\nc"));
  it("renames words only", () => expect(rename('lock "lock" # lock\nlocked lock', "lock", "stop")).toBe('stop "lock" # lock\nlocked stop'));
  it("changes the order", () => expect(reorder("aa\n# x\nb\nccc", [{ start: 0, end: 2 }, { start: 7, end: 8 }, { start: 9, end: 12 }], [2, 0, 1])).toBe("ccc\n# x\naa\nb"));
  it("compares", () => expect(diff("a\nb\nc", "a\nx\nc\nd").map((l) => l.sign + l.text)).toEqual([" a", "-b", "+x", " c", "+d"]));
  it("shows durations", () => expect([0, 1000, 599000, 90061000].map(duration)).toEqual(["at the same time", "1 s", "9 min 59 s", "1 d 1 h"]));
});
