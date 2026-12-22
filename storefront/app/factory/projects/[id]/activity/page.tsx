import Link from "next/link";
import { notFound, redirect } from "next/navigation";

import { ActivityFilterBar } from "@/components/factory/activity/filter-bar";
import { LiveActivity } from "@/components/factory/activity/live-activity";
import { activityQuery, type ActivityFilters, type ActivityPage } from "@/components/factory/activity/model";
import { Button } from "@/components/ui/button";
import { factory } from "@/lib/auth";
import type { Member, Project, ProjectRepo } from "@/lib/types";

export const metadata = { title: "Activity | Oido Software Factory" };

const one = (v: string | string[] | undefined) => (typeof v === "string" ? v : "");

export default async function ActivityPage({ params, searchParams }: PageProps<"/factory/projects/[id]/activity">) {
  const [{ id }, sp] = await Promise.all([params, searchParams]);
  const base = `/projects/${encodeURIComponent(id)}`;
  const path = `/factory/projects/${id}/activity`;
  // unknown values are dropped by activityQuery, here and in every request
  const raw: ActivityFilters = { area: one(sp.area), actor: one(sp.actor), user: one(sp.user), order: one(sp.order) };
  const q = activityQuery(raw);
  const filters = Object.fromEntries(new URLSearchParams(q)) as ActivityFilters;
  // keyset cursor: ?before=<id> (newest first) or ?after=<id> (oldest first)
  const id1 = (v: string | string[] | undefined) => (/^[1-9]\d{0,18}$/.test(one(v)) ? Number(one(v)) : undefined);
  const asc = filters.order === "asc";
  const cursor = asc ? { after: id1(sp.after) } : { before: id1(sp.before) };
  const cq = activityQuery(filters, cursor);
  const [proj, activity, members] = await Promise.all([
    factory<{ project: Project; repos: ProjectRepo[] }>(base),
    factory<ActivityPage>(`${base}/activity${cq && `?${cq}`}`),
    factory<Member[]>(`${base}/members`),
  ]);
  if (proj.status === 401 || activity.status === 401) redirect("/");
  if (proj.status === 404 || activity.status === 404) notFound();

  return (
    <div className="mx-auto flex w-full max-w-5xl flex-col gap-6">
      <h1 className="min-w-0 break-words text-3xl font-semibold tracking-tight">Activity</h1>
      <ActivityFilterBar filters={filters} members={(members.status === 200 && members.data) || []} />
      {activity.status === 200 ? (
        // keyed by the filters: a new filter starts from its server-rendered first page
        <>
          <LiveActivity key={cq} projectId={id} initial={activity.data!} filters={filters} title="Events" live={!cursor.before && !cursor.after} paged />
          <nav aria-label="Pages" className="flex gap-2">
            {(cursor.before || cursor.after) && (
              <Button variant="outline" render={<Link href={`${path}${q && `?${q}`}`} />} nativeButton={false}>
                {asc ? "Oldest" : "Newest"}
              </Button>
            )}
            {activity.data!.has_more && activity.data!.events.length > 0 && (
              <Button
                variant="outline"
                render={<Link href={`${path}?${activityQuery(filters, { [asc ? "after" : "before"]: activity.data!.events.at(-1)!.id })}`} />}
                nativeButton={false}
              >
                {asc ? "Next" : "Older"}
              </Button>
            )}
          </nav>
        </>
      ) : (
        <p className="text-destructive">Couldn&apos;t load the activity. Try again in a moment.</p>
      )}
    </div>
  );
}
