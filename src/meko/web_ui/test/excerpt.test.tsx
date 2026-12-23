// @vitest-environment happy-dom
// A long search result shows the part around the question's words until it's opened.
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it } from "vitest";
import { ExpandableText } from "../src/components/ExpandableText";
import { excerpt } from "../src/lib/excerpt";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const manual = "The manual's start. " + "Filler words here. ".repeat(300) + "Set the flange torque to 40 Nm. " + "More filler. ".repeat(300);

it("cuts a text around the query's words", () => {
  const got = excerpt(manual, "what is the flange torque", 200);
  expect(got).toContain("flange torque to 40 Nm");
  expect(got.length).toBeLessThanOrEqual(202);
  expect(got.startsWith("…") && got.endsWith("…")).toBe(true);
  // Short lines: the match would be under a limit of six of them.
  const rows = Array.from({ length: 200 }, (_, i) => `MC${1000 + i},Oslo,E${i}`).join("\n");
  expect(excerpt(rows, "MC1100", 200)).toMatch(/^[^\n]*MC1100,Oslo,E100[^\n]*$/);
  expect(excerpt("Short text.", "flange", 200)).toBe("Short text.");
  expect(excerpt(manual, "unrelated", 200).startsWith("The manual's start.")).toBe(true);
});

it("shows that part, and all of it once opened", () => {
  const el = document.createElement("div");
  const root = createRoot(el);
  act(() => root.render(<ExpandableText text={manual} lines={6} query="flange torque" />));
  expect(el.querySelector("p")!.textContent).toContain("flange torque to 40 Nm");
  expect(el.querySelector("p")!.textContent).not.toContain("The manual's start");
  act(() => el.querySelector("button")!.click());
  expect(el.querySelector("p")!.textContent).toBe(manual);
  act(() => root.unmount());
});
