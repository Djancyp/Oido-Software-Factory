"use client";

import { Fragment, useCallback, useEffect, useRef, useState, type ReactNode } from "react";

import { ActivityRow, TIME } from "@/components/factory/activity/activity-row";
import { activityQuery, merge, type ActivityFilters, type ActivityPage } from "@/components/factory/activity/model";
import { Button } from "@/components/ui/button";
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";

// "Today", "Yesterday", "Monday, December 21" (year only when not this one).
function dayLabel(iso: string) {
  const d = new Date(iso);
  const now = new Date();
  const days = Math.round((new Date(now.toDateString()).getTime() - new Date(d.toDateString()).getTime()) / 86_400_000);
  if (days === 0) return "Today";
  if (days === 1) return "Yesterday";
  const year = d.getFullYear() === now.getFullYear() ? undefined : "numeric";
  return d.toLocaleDateString(undefined, { weekday: "long", month: "long", day: "numeric", year });
}

// Live project activity (audit.md step 5). The project's event stream says
// `activity` when the audit trail grows: fetch what's after the newest event
// shown (the cursor is the truth, so a dropped notification or a reconnect
// loses nothing). The board's `change` events are LiveRefresh's job.
// `filters` go on every request; oldest first (order=asc) is never live: it
// pages forward with after=<last id>. `live={false}` drops the subscription.
// `paged`: the page owns paging (Older/Newest links), so no "Show older".
export function LiveActivity({
  projectId,
  initial,
  filters = {},
  live = true,
  paged = false,
  title = "Activity",
  action,
}: {
  projectId: string;
  initial: ActivityPage;
  filters?: ActivityFilters;
  live?: boolean;
  paged?: boolean;
  title?: string;
  action?: ReactNode;
}) {
  const [events, setEvents] = useState(initial.events);
  const [more, setMore] = useState(initial.has_more);
  const [error, setError] = useState(false);
  const fq = activityQuery(filters);
  const asc = filters.order === "asc";
  const follow = live && !asc;
  const top = useRef(initial.events[0]?.id ?? 0);
  const busy = useRef(false);
  const base = `/api/factory/projects/${encodeURIComponent(projectId)}/activity`;

  const fetchPage = useCallback(
    async (cursor: { after?: number; before?: number }): Promise<ActivityPage> => {
      const res = await fetch(`${base}?${activityQuery(Object.fromEntries(new URLSearchParams(fq)), cursor)}`, { cache: "no-store" });
      if (!res.ok) throw new Error(String(res.status));
      return res.json();
    },
    [base, fq],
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
    if (!follow) return;
    const es = new EventSource(`/api/factory/projects/${encodeURIComponent(projectId)}/events`);
    es.addEventListener("activity", catchUp);
    es.addEventListener("open", catchUp); // reconnected: whatever was missed
    return () => es.close();
  }, [follow, projectId, catchUp]);

  const older = async () => {
    try {
      const last = events[events.length - 1].id;
      const page = await fetchPage(asc ? { after: last } : { before: last });
      setEvents((list) => [...list, ...page.events.filter((e) => !list.some((x) => x.id === e.id))]);
      setMore(page.has_more);
    } catch {
      setError(true);
    }
  };

  // Day headings use the browser's local date, so they appear after mount only.
  const [mounted, setMounted] = useState(false);
  useEffect(() => setMounted(true), []);
  const day = (iso: string) => new Date(iso).toLocaleDateString();

  return (
    <Card>
      <CardHeader>
        <CardTitle>{title}</CardTitle>
        <CardDescription>
          Everything people, agents, GitHub and triage did on this project{follow ? ", as it happens" : ""}.
        </CardDescription>
        {action && <CardAction>{action}</CardAction>}
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        {error && <p className="text-sm text-destructive">Couldn&apos;t load the latest activity; it will retry on the next update.</p>}
        {events.length === 0 ? (
          <p className="text-muted-foreground">
            {fq.replace(/(^|&)order=\w+/, "") ? "Nothing matches these filters. Try clearing them." : "Nothing here yet. Activity shows up once someone works on a ticket."}
          </p>
        ) : (
          <ol aria-label={`Project activity, ${asc ? "oldest" : "newest"} first`} aria-live="polite" className="flex flex-col">
            {events.map((e, i) => (
              <Fragment key={e.id}>
                {mounted && (i === 0 || day(e.created_at) !== day(events[i - 1].created_at)) && (
                  <li role="presentation" className="sticky top-0 z-10 -mx-1 mt-4 mb-3 bg-card px-1 py-1.5 text-sm font-semibold first:mt-0">
                    <h3>{dayLabel(e.created_at)}</h3>
                  </li>
                )}
                <ActivityRow e={e} projectId={projectId} time={TIME} />
              </Fragment>
            ))}
          </ol>
        )}
        {more && !paged && (
          <Button variant="outline" size="sm" className="self-start" onClick={older}>
            {asc ? "Show more" : "Show older"}
          </Button>
        )}
      </CardContent>
    </Card>
  );
}
