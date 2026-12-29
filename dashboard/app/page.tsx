import Link from "next/link";
import { first, money, statuses, time } from "../lib/format";
import { listPayments } from "../lib/payments";
import { Refresh } from "./refresh";

type Props = { searchParams: Promise<Record<string, string | string[] | undefined>> };

export default async function Payments({ searchParams }: Props) {
  const query = await searchParams;
  const status = statuses.find((s) => s === first(query.status)) ?? "";
  const after = first(query.after);
  const { data, next } = await listPayments(status, after);

  return (
    <>
      <header>
        <h1>Payments</h1>
        {!after && <Refresh />}
      </header>
      <nav aria-label="Filter by status">
        {["", ...statuses].map((s) => (
          <Link key={s} href={s ? `/?status=${s}` : "/"} aria-current={s === status ? "page" : undefined}>
            {s || "all"}
          </Link>
        ))}
      </nav>
      {data.length === 0 ? (
        <p>No payments here yet.</p>
      ) : (
        <table>
          <thead>
            <tr>
              <th>Reference</th>
              <th className="number">Amount</th>
              <th>Card</th>
              <th>Status</th>
              <th>Created (UTC)</th>
            </tr>
          </thead>
          <tbody>
            {data.map((p) => (
              <tr key={p.id}>
                <td><Link href={`/payments/${p.id}`}>{p.reference}</Link></td>
                <td className="number">{money(p.amount, p.currency)}</td>
                <td>•••• {p.card_last4}</td>
                <td><span className={`status ${p.status}`}>{p.status}</span></td>
                <td>{time(p.created_at)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {next && <Link href={`/?${new URLSearchParams({ status, after: next })}`}>Older payments</Link>}
    </>
  );
}
