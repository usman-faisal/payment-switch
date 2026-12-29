"use client";

export default function Failed({ reset }: { reset: () => void }) {
  return (
    <>
      <h1>Payments are not available</h1>
      <p role="alert">The list could not be loaded. Try again in a moment.</p>
      <button onClick={reset}>Try again</button>
    </>
  );
}
