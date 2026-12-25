import { expect, it } from "vitest";
import { runs } from "./parts";
import type { Step } from "./types";

const step = (seconds: number, user: string, outcome?: string): Step => ({
  event: { type: "a", at: new Date(seconds * 1000).toISOString(), fields: { user } },
  decision: { at: "", given: outcome ? [{ outcome, rule: "r" }] : [] },
});

it("joins equal events, but keeps pauses, differences and the last one", () => {
  const steps = [step(0, "x"), step(1, "x"), step(2, "x"), step(3600, "x"), step(3601, "y"), step(3602, "y", "lock"), step(3603, "y", "lock")];
  expect(runs(steps).map((r) => r.steps.length)).toEqual([3, 1, 1, 1, 1]);
});
