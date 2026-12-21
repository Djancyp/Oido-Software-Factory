"use client";

import { useRouter } from "next/navigation";
import { useCallback, useEffect, useRef, useState } from "react";

import { AREAS, describe, merge, quote, type ActivityPage } from "@/components/factory/activity/model";
import { Button } from "@/components/ui/button";
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";

const ACTOR_LABEL: Record<string, string> = { github: "GitHub", triage: "Triage", system: "Factory" };
// Local time, formatted in the browser only: the server renders in its own
// time zone, so the first paint shows nothing rather than a wrong hour.
function When({ iso }: { iso: string }) {
  const [text, setText] = useState("");
  useEffect(() => setText(new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" })), [iso]);
  return <time dateTime={iso}>{text}</time>;
}

// Live project activity (audit.md step 5). The project's event stream says
// `activity` when the audit trail grows: fetch what's after the newest event
// shown (the cursor is the truth, so a dropped notification or a reconnect
// loses nothing). `change` means the board changed: re-render the server
// parts of the page (agents now, queue), debounced.
export function LiveActivity({
  projectId,
  projectKey,
  initial,
}: {
  projectId: string;
  projectKey: string;
  initial: ActivityPage;
}) {
  const router = useRouter();
  const [area, setArea] = useState("");
  const [events, setEvents] = useState(initial.events);
  const [more, setMore] = useState(initial.has_more);
  const [error, setError] = useState(false);
  const top = useRef(initial.events[0]?.id ?? 0);
  const busy = useRef(false);
  const base = `/api/factory/projects/${encodeURIComponent(projectId)}/activity`;

  const fetchPage = useCallback(
    async (params: Record<string, string | number>): Promise<ActivityPage> => {
      const q = new URLSearchParams({
        ...Object.fromEntries(Object.entries(params).map(([k, v]) => [k, String(v)])),
        ...(area ? { area } : {}),
      });
      const res = await fetch(`${base}?${q}`, { cache: "no-store" });
      if (!res.ok) throw new Error(String(res.status));
      return res.json();
    },
    [base, area],
  );

  const reload = useCallback(async () => {
    try {
      const page = await fetchPage({});
      top.current = page.events[0]?.id ?? 0;
      setEvents(page.events);
      setMore(page.has_more);
      setError(false);
    } catch {
      setError(true);
    }
  }, [fetchPage]);

  const catchUp = useCallback(async () => {
    if (busy.current) return; // one at a time; the next wake-up fetches the rest
    busy.current = true;
    try {
      const page = await fetchPage({ after: top.current });
      if (page.has_more) return reload(); // more than a page arrived: start from the top
      if (page.events.length) {
        top.current = page.events[0].id;
        setEvents((list) => merge(list, page.events));
      }
      setError(false);
    } catch {
      setError(true);
    } finally {
      busy.current = false;
    }
  }, [fetchPage, reload]);

  // a different filter: its own newest page
  const first = useRef(true);
  useEffect(() => {
    if (first.current) {
      first.current = false;
      return;
    }
    reload();
  }, [reload]);

  useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    const refresh = () => {
      clearTimeout(timer);
      timer = setTimeout(() => router.refresh(), 500);
    };
    const es = new EventSource(`/api/factory/projects/${encodeURIComponent(projectId)}/events`);
    es.addEventListener("activity", catchUp);
    es.addEventListener("change", refresh);
    es.addEventListener("open", () => {
      catchUp(); // reconnected: whatever was missed
      refresh();
    });
    return () => {
      clearTimeout(timer);
      es.close();
    };
  }, [projectId, router, catchUp]);

  const older = async () => {
    try {
      const page = await fetchPage({ before: events[events.length - 1].id });
      setEvents((list) => [...list, ...page.events.filter((e) => !list.some((x) => x.id === e.id))]);
      setMore(page.has_more);
    } catch {
      setError(true);
    }
  };

  const taskHref = (key: string | null | undefined) => key && `/factory/projects/${projectId}/board?task=${encodeURIComponent(key)}`;

  return (
    <Card>
      <CardHeader>
        <CardTitle>Activity</CardTitle>
        <CardDescription>Everything people, agents, GitHub and triage did on this project, as it happens.</CardDescription>
        <CardAction>
          <NativeSelect size="sm" aria-label="Show activity for" value={area} onChange={(e) => setArea(e.target.value)}>
            {Object.entries(AREAS).map(([v, label]) => (
              <NativeSelectOption key={v} value={v}>
                {label}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </CardAction>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        {error && <p className="text-sm text-destructive">Couldn&apos;t load the latest activity; it will retry on the next update.</p>}
        {events.length === 0 ? (
          <p className="text-muted-foreground">Nothing here yet.</p>
        ) : (
          <ol aria-label="Project activity, newest first" aria-live="polite" className="flex flex-col gap-3">
            {events.map((e) => {
              const said = quote(e);
              const href = taskHref(e.task_key);
              return (
                <li key={e.id} className="flex flex-col gap-0.5 text-sm">
                  <span>
                    <span className="font-medium">{ACTOR_LABEL[e.actor_kind ?? ""] ?? e.actor_name}</span>{" "}
                    {href ? (
                      <a href={href} className="hover:underline">
                        {describe(e)}
                      </a>
                    ) : (
                      describe(e)
                    )}
                    <span className="text-muted-foreground">
                      {" · "}
                      <When iso={e.created_at} />
                    </span>
                  </span>
                  {/* agent-written text: shown as plain text, never as markup */}
                  {said && <span className="line-clamp-3 whitespace-pre-wrap text-muted-foreground">{said}</span>}
                  {e.detail?.pr_url && e.action === "agent.complete" && (
                    <a href={e.detail.pr_url} target="_blank" rel="noreferrer noopener" className="w-fit text-xs text-primary hover:underline">
                      {e.detail.pr_url}
                    </a>
                  )}
                </li>
              );
            })}
          </ol>
        )}
        {more && (
          <Button variant="outline" size="sm" className="self-start" onClick={older}>
            Show older
          </Button>
        )}
      </CardContent>
    </Card>
  );
}
