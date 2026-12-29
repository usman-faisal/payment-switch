export const statuses = ["pending", "approved", "declined", "reversing", "reversed"] as const;

export type Payment = {
  id: string;
  reference: string;
  amount: number;
  currency: string;
  card_last4: string;
  status: (typeof statuses)[number];
  response_code?: string;
  created_at: string;
};

// Every currency the API accepts has two decimals. Intl would show PKR without them.
export function money(minor: number, currency: string): string {
  return new Intl.NumberFormat("en", {
    style: "currency",
    currency,
    currencyDisplay: "code",
    minimumFractionDigits: 2,
  }).format(minor / 100);
}

export function time(iso: string): string {
  return new Date(iso).toLocaleString("en-GB", { dateStyle: "medium", timeStyle: "medium", timeZone: "UTC" });
}

export function first(value: string | string[] | undefined): string {
  return (Array.isArray(value) ? value[0] : value) ?? "";
}
