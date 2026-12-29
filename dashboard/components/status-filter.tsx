import Link from "next/link";
import { statuses } from "../lib/format";

export function StatusFilter({ current }: { current: string }) {
  return (
    <nav aria-label="Filter by status">
      {["", ...statuses].map((s) => (
        <Link key={s} href={s ? `/?status=${s}` : "/"} aria-current={s === current ? "page" : undefined}>
          {s || "all"}
        </Link>
      ))}
    </nav>
  );
}
