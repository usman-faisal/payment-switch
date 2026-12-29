import Link from "next/link";
import { money, time } from "../lib/format";
import type { Payment } from "../lib/format";
import { Status } from "./status";

export function PaymentsTable({ payments }: { payments: Payment[] }) {
  if (payments.length === 0) return <p>No payments here yet.</p>;
  return (
    <table>
      <caption className="hidden">Payments, newest first</caption>
      <thead>
        <tr>
          <th scope="col">Reference</th>
          <th scope="col" className="number">Amount</th>
          <th scope="col">Card</th>
          <th scope="col">Status</th>
          <th scope="col">Created (UTC)</th>
        </tr>
      </thead>
      <tbody>
        {payments.map((p) => (
          <tr key={p.id}>
            <th scope="row"><Link href={`/payments/${p.id}`}>{p.reference}</Link></th>
            <td className="number">{money(p.amount, p.currency)}</td>
            <td><span className="hidden">ending in </span><span aria-hidden="true">•••• </span>{p.card_last4}</td>
            <td><Status value={p.status} /></td>
            <td>{time(p.created_at)}</td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}
