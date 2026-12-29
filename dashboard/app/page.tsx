import Link from "next/link";
import { PaymentsTable } from "../components/payments-table";
import { Refresh } from "../components/refresh";
import { StatusFilter } from "../components/status-filter";
import { first, statuses } from "../lib/format";
import { listPayments } from "../lib/payments";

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
      <StatusFilter current={status} />
      <PaymentsTable payments={data} />
      {next && <Link href={`/?${new URLSearchParams({ status, after: next })}`}>Older payments</Link>}
    </>
  );
}
