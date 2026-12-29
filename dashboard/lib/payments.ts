import "server-only";

export type { Payment } from "./format";
import type { Payment } from "./format";

export type Page = { data: Payment[]; next: string };

async function gateway(path: string): Promise<Response> {
  return fetch(`${process.env.GATEWAY_URL}${path}`, {
    headers: { apikey: process.env.MERCHANT_KEY ?? "" },
    cache: "no-store",
    signal: AbortSignal.timeout(5000),
  });
}

export async function listPayments(status: string, after: string): Promise<Page> {
  const response = await gateway(`/v1/payments?${new URLSearchParams({ status, after })}`);
  if (!response.ok) throw new Error(`gateway answered ${response.status}`);
  return response.json();
}

export async function getPayment(id: string): Promise<Payment | null> {
  const response = await gateway(`/v1/payments/${encodeURIComponent(id)}`);
  if (response.status === 404) return null;
  if (!response.ok) throw new Error(`gateway answered ${response.status}`);
  return response.json();
}
