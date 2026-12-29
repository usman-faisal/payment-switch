import { readFileSync } from "node:fs";
import { expect, test } from "vitest";

const css = readFileSync(new URL("./globals.css", import.meta.url), "utf8");
const tokens = new Map(
  [...css.matchAll(/--(\w+): light-dark\((#\w+), (#\w+)\)/g)].map((m) => [m[1], [m[2], m[3]]]),
);

function luminance(hex: string): number {
  const full = hex.length === 4 ? hex.replace(/[^#]/g, "$&$&") : hex;
  const [r, g, b] = [1, 3, 5].map((i) => {
    const c = parseInt(full.slice(i, i + 2), 16) / 255;
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

function contrast(a: string, b: string): number {
  const [low, high] = [luminance(a), luminance(b)].sort((x, y) => x - y);
  return (high + 0.05) / (low + 0.05);
}

test.each(["text", "muted", "good", "bad", "wait"])("--%s is readable in both themes", (name) => {
  for (const theme of [0, 1]) {
    expect(contrast(tokens.get(name)![theme], tokens.get("page")![theme])).toBeGreaterThanOrEqual(4.5);
  }
});
