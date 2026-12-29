"use client";

import { useRouter } from "next/navigation";
import { useEffect, useState } from "react";

export function Refresh() {
  const router = useRouter();
  const [live, setLive] = useState(false);

  useEffect(() => {
    if (!live) return;
    const timer = setInterval(() => router.refresh(), 2000);
    return () => clearInterval(timer);
  }, [live, router]);

  return (
    <label>
      <input type="checkbox" checked={live} onChange={(e) => setLive(e.target.checked)} /> Live
    </label>
  );
}
