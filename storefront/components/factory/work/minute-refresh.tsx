"use client";

import { useRouter } from "next/navigation";
import { useEffect } from "react";

// Lease renewals and leases running out send no event (board.md, Work view),
// so LiveRefresh alone would let the countdowns drift: re-read every minute
// while the page is visible, and when it becomes visible again.
export function MinuteRefresh() {
  const router = useRouter();
  useEffect(() => {
    const refresh = () => {
      if (document.visibilityState === "visible") router.refresh();
    };
    const timer = setInterval(refresh, 60_000);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, [router]);
  return null;
}
