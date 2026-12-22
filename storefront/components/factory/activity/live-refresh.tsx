"use client";

import { useRouter } from "next/navigation";
import { useEffect } from "react";

// Keeps a server-rendered project page live: the project's event stream says
// `change` (board moved) or `activity` (audit grew); re-render the server
// parts, debounced. `open` also fires on reconnect, so nothing missed stays missed.
export function LiveRefresh({ projectId }: { projectId: string }) {
  const router = useRouter();
  useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    const refresh = () => {
      clearTimeout(timer);
      timer = setTimeout(() => router.refresh(), 500);
    };
    const es = new EventSource(`/api/factory/projects/${encodeURIComponent(projectId)}/events`);
    for (const ev of ["change", "activity", "open"]) es.addEventListener(ev, refresh);
    return () => {
      clearTimeout(timer);
      es.close();
    };
  }, [projectId, router]);
  return null;
}
