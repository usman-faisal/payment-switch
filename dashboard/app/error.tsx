"use client";

export default function Failed({ reset }: { reset: () => void }) {
  return (
    <>
      <h1>Payments are not available</h1>
      <button onClick={reset}>Try again</button>
    </>
  );
}
