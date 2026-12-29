import Link from "next/link";
import { notFound } from "next/navigation";
import { money, time } from "../../../lib/format";
import { getPayment } from "../../../lib/payments";

export default async function PaymentPage({ params }: { params: Promise<{ id: string }> }) {
  const payment = await getPayment((await params).id);
  if (!payment) notFound();

  return (
    <>
      <Link href="/">All payments</Link>
      <h1>{money(payment.amount, payment.currency)}</h1>
      <dl>
        <dt>Status</dt>
        <dd><span className={`status ${payment.status}`}>{payment.status}</span></dd>
        <dt>Reference</dt>
        <dd>{payment.reference}</dd>
        <dt>Card</dt>
        <dd>•••• {payment.card_last4}</dd>
        <dt>Issuer response</dt>
        <dd>{payment.response_code ?? "none"}</dd>
        <dt>Created (UTC)</dt>
        <dd>{time(payment.created_at)}</dd>
      </dl>
    </>
  );
}
