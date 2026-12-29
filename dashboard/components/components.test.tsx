// @vitest-environment jsdom
import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import axe from "axe-core";
import { expect, test, vi } from "vitest";
import type { Payment } from "../lib/format";
import { PaymentsTable } from "./payments-table";
import { Refresh } from "./refresh";
import { StatusFilter } from "./status-filter";

const refresh = vi.fn();
vi.mock("next/navigation", () => ({ useRouter: () => ({ refresh }) }));

const payment: Payment = {
  id: "p1",
  reference: "order-7",
  amount: 12550,
  currency: "PKR",
  card_last4: "4242",
  status: "approved",
  created_at: "2026-12-30T10:00:00Z",
};

test("a payment is a row named by its reference", () => {
  render(<PaymentsTable payments={[payment]} />);
  const row = screen.getByRole("row", { name: /order-7/ });
  expect(within(row).getByRole("rowheader").textContent).toBe("order-7");
  expect(within(row).getByRole("link").getAttribute("href")).toBe("/payments/p1");
  expect(row.textContent).toContain("PKR\u00a0125.50");
});

test("an empty list says so", () => {
  render(<PaymentsTable payments={[]} />);
  expect(screen.queryByRole("table")).toBeNull();
  expect(screen.getByText("No payments here yet.")).toBeTruthy();
});

test("the filter marks the current status", () => {
  render(<StatusFilter current="declined" />);
  expect(screen.getByRole("link", { current: "page" }).textContent).toBe("declined");
});

test("live refresh starts and stops from the keyboard", async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
  render(<Refresh />);

  await user.tab();
  await user.keyboard(" ");
  act(() => vi.advanceTimersByTime(4100));
  expect(refresh).toHaveBeenCalledTimes(2);

  await user.keyboard(" ");
  act(() => vi.advanceTimersByTime(4100));
  expect(refresh).toHaveBeenCalledTimes(2);
  vi.useRealTimers();
});

test("axe finds no accessibility problems", async () => {
  const { container } = render(
    <main>
      <h1>Payments</h1>
      <Refresh />
      <StatusFilter current="" />
      <PaymentsTable payments={[payment]} />
    </main>,
  );
  // jsdom has no layout, so contrast is checked in tokens.test.ts instead.
  const { violations } = await axe.run(container, { rules: { "color-contrast": { enabled: false } } });
  expect(violations.map((v) => v.id)).toEqual([]);
});
