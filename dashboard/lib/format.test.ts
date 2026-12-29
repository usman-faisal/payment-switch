import { expect, test } from "vitest";
import { first, money } from "./format";

test("amounts are shown with two decimals", () => {
  expect(money(12550, "PKR")).toBe("PKR\u00a0125.50");
  expect(money(5, "USD")).toBe("USD\u00a00.05");
});

test("a repeated query parameter counts once", () => {
  expect(first(["approved", "declined"])).toBe("approved");
  expect(first(undefined)).toBe("");
});
