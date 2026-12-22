import { notFound, redirect } from "next/navigation";

import { ActivityFilterBar } from "@/components/factory/activity/filter-bar";
import { LiveActivity } from "@/components/factory/activity/live-activity";
import { activityQuery, type ActivityFilters, type ActivityPage } from "@/components/factory/activity/model";
import { factory } from "@/lib/auth";
import type { Member, Project, ProjectRepo } from "@/lib/types";

export const metadata = { title: "Activity | Oido Software Factory" };

const one = (v: string | string[] | undefined) => (typeof v === "string" ? v : "");

export default async function ActivityPage({ params, searchParams }: PageProps<"/factory/projects/[id]/activity">) {
  const [{ id }, sp] = await Promise.all([params, searchParams]);
  const base = `/projects/${encodeURIComponent(id)}`;
  // unknown values are dropped by activityQuery, here and in every request
  const raw: ActivityFilters = { area: one(sp.area), actor: one(sp.actor), user: one(sp.user), order: one(sp.order) };
  const q = activityQuery(raw);
  const filters = Object.fromEntries(new URLSearchParams(q)) as ActivityFilters;
  const [proj, activity, members] = await Promise.all([
    factory<{ project: Project; repos: ProjectRepo[] }>(base),
    factory<ActivityPage>(`${base}/activity${q && `?${q}`}`),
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
        <LiveActivity key={q} projectId={id} initial={activity.data!} filters={filters} title="Events" />
      ) : (
        <p className="text-destructive">Couldn&apos;t load the activity. Try again in a moment.</p>
      )}
    </div>
  );
}
