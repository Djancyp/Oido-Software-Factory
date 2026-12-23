import { FolderPlusIcon, SearchXIcon, TriangleAlertIcon } from "lucide-react";
import Link from "next/link";
import { redirect } from "next/navigation";
import { Suspense } from "react";

import { NeedsYou } from "@/components/factory/needs-you";
import { NewProjectDialog } from "@/components/factory/new-project-dialog";
import { ATTENTION, type ProjectStats } from "@/components/factory/project-stats";
import { ProjectRow } from "@/components/factory/projects-overview";
import { Button } from "@/components/ui/button";
import { Card, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import { ItemGroup } from "@/components/ui/item";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Skeleton } from "@/components/ui/skeleton";
import { factory, getInstallations } from "@/lib/auth";

export const metadata = { title: "Projects | Oido Software Factory" };

// ?sort= orders, server-side so it works without JavaScript.
const SORTS = {
  activity: { label: "Last activity", by: (a: ProjectStats, b: ProjectStats) => b.last_activity_at.localeCompare(a.last_activity_at) },
  name: { label: "Name", by: (a: ProjectStats, b: ProjectStats) => a.name.localeCompare(b.name) },
  open: { label: "Most open tasks", by: (a: ProjectStats, b: ProjectStats) => b.open_tasks - a.open_tasks },
} as const;
type Sort = keyof typeof SORTS;

// The filter box only earns its place on a longer list.
const FILTER_FROM = 7;

function Stat({ label, value }: { label: string; value: number }) {
  return (
    <Card size="sm">
      <CardHeader>
        <CardDescription>{label}</CardDescription>
        <CardTitle className="text-3xl tabular-nums">{value}</CardTitle>
      </CardHeader>
    </Card>
  );
}

function OverviewSkeleton() {
  return (
    <div className="flex flex-col gap-6" aria-busy="true" aria-label="Loading project overview">
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
        {Array.from({ length: 3 }, (_, i) => (
          <Skeleton key={i} className="h-24 rounded-xl" />
        ))}
      </div>
      <div className="flex flex-col gap-2.5">
        {Array.from({ length: 3 }, (_, i) => (
          <Skeleton key={i} className="h-20 rounded-lg" />
        ))}
      </div>
    </div>
  );
}

async function Overview({ sort, q }: { sort: Sort; q: string }) {
  const installations = await getInstallations();
  const res = await factory<ProjectStats[]>("/projects/stats").catch(() => null);
  if (res?.status === 401) redirect("/");

  if (!res || res.status !== 200 || !Array.isArray(res.data)) {
    return (
      <Empty className="border">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <TriangleAlertIcon />
          </EmptyMedia>
          <EmptyTitle>Project overview couldn&apos;t be loaded</EmptyTitle>
          <EmptyDescription>Something went wrong while fetching your projects. Try again in a moment.</EmptyDescription>
        </EmptyHeader>
        <EmptyContent>
          <Button render={<Link href="/factory" />} nativeButton={false}>
            Try again
          </Button>
        </EmptyContent>
      </Empty>
    );
  }

  const projects = res.data;
  if (projects.length === 0) {
    return (
      <Empty className="flex-1 border">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <FolderPlusIcon />
          </EmptyMedia>
          <EmptyTitle>No projects yet</EmptyTitle>
          <EmptyDescription>
            A project groups the repositories Oido works on together. Create your first one to see an overview here.
          </EmptyDescription>
        </EmptyHeader>
        <EmptyContent>
          <NewProjectDialog installations={installations} variant="default" />
        </EmptyContent>
      </Empty>
    );
  }

  const sum = (f: (p: ProjectStats) => number) => projects.reduce((n, p) => n + f(p), 0);
  // ponytail: sums flags, so a task both blocked and overdue counts twice;
  // add a distinct count to /projects/stats if that matters.
  const waiting = sum((p) => ATTENTION.reduce((n, a) => n + p[a.field], 0));
  const needle = q.trim().toLowerCase();
  const filterable = projects.length >= FILTER_FROM;
  const shown = projects
    .filter((p) => !filterable || !needle || p.name.toLowerCase().includes(needle) || p.key.toLowerCase().includes(needle))
    .sort(SORTS[sort].by);

  return (
    <div className="flex flex-col gap-6">
      <section aria-label="Totals" className="grid grid-cols-1 gap-4 sm:grid-cols-3">
        <Stat label="Projects" value={projects.length} />
        <Stat label="Agents working now" value={sum((p) => p.agents_working)} />
        <Stat label="Waiting on a person" value={waiting} />
      </section>

      <NeedsYou projects={projects} />

      <section aria-label="Projects" className="flex flex-col gap-3">
        {projects.length > 1 && (
          <form method="get" className="flex flex-wrap items-center gap-2" role="search" aria-label="Sort and filter projects">
            {filterable && (
              <Input name="q" type="search" defaultValue={q} placeholder="Filter by name or key" aria-label="Filter by name or key" className="w-full sm:w-64" />
            )}
            <NativeSelect name="sort" defaultValue={sort} aria-label="Sort projects">
              {Object.entries(SORTS).map(([k, s]) => (
                <NativeSelectOption key={k} value={k}>
                  {s.label}
                </NativeSelectOption>
              ))}
            </NativeSelect>
            <Button type="submit" variant="outline">
              Apply
            </Button>
          </form>
        )}
        {shown.length === 0 ? (
          <Empty className="border">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <SearchXIcon />
              </EmptyMedia>
              <EmptyTitle>No project matches &ldquo;{q.trim()}&rdquo;</EmptyTitle>
              <EmptyDescription>Filter matches project names and keys.</EmptyDescription>
            </EmptyHeader>
            <EmptyContent>
              <Button variant="outline" render={<Link href={sort === "activity" ? "/factory" : `/factory?sort=${sort}`} />} nativeButton={false}>
                Clear filter
              </Button>
            </EmptyContent>
          </Empty>
        ) : (
          <ItemGroup className="gap-2.5">
            {shown.map((p) => (
              <ProjectRow key={p.id} p={p} />
            ))}
          </ItemGroup>
        )}
      </section>
    </div>
  );
}

export default async function Factory({ searchParams }: PageProps<"/factory">) {
  const sp = await searchParams;
  const sort: Sort = typeof sp.sort === "string" && Object.hasOwn(SORTS, sp.sort) ? (sp.sort as Sort) : "activity";
  const q = typeof sp.q === "string" ? sp.q.slice(0, 100) : "";
  return (
    <div className="mx-auto flex w-full max-w-5xl flex-1 flex-col gap-6">
      <h1 className="text-3xl font-semibold tracking-tight">Projects</h1>
      <Suspense key={`${sort}:${q}`} fallback={<OverviewSkeleton />}>
        <Overview sort={sort} q={q} />
      </Suspense>
    </div>
  );
}
