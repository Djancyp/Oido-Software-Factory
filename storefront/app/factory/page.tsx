import { ArrowRightIcon, FolderPlusIcon, TriangleAlertIcon } from "lucide-react";
import Link from "next/link";
import { redirect } from "next/navigation";
import { Suspense } from "react";

import { NewProjectDialog } from "@/components/factory/new-project-dialog";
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
import { Skeleton } from "@/components/ui/skeleton";
import { factory, getInstallations } from "@/lib/auth";

export const metadata = { title: "Projects | Oido Software Factory" };

type ProjectStats = {
  id: string;
  name: string;
  key: string;
  updated_at: string;
  open_tasks: number;
  active_tasks: number;
  repos: number;
};

const plural = (n: number, one: string, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;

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
      <div className="grid grid-cols-2 gap-4 lg:grid-cols-4">
        {Array.from({ length: 4 }, (_, i) => (
          <Skeleton key={i} className="h-24 rounded-xl" />
        ))}
      </div>
      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
        {Array.from({ length: 3 }, (_, i) => (
          <Skeleton key={i} className="h-32 rounded-xl" />
        ))}
      </div>
    </div>
  );
}

async function Overview() {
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

  return (
    <div className="flex flex-col gap-6">
      <section aria-label="Totals" className="grid grid-cols-2 gap-4 lg:grid-cols-4">
        <Stat label="Projects" value={projects.length} />
        <Stat label="Open tasks" value={sum((p) => p.open_tasks)} />
        <Stat label="In progress" value={sum((p) => p.active_tasks)} />
        <Stat label="Linked repositories" value={sum((p) => p.repos)} />
      </section>

      <section aria-label="Projects" className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
        {projects.map((p) => (
          <Card key={p.id} size="sm">
            <CardHeader>
              <CardDescription className="font-mono">{p.key}</CardDescription>
              <CardTitle className="break-words">{p.name}</CardTitle>
              <p className="text-sm text-muted-foreground">
                {plural(p.open_tasks, "open task")} · {p.active_tasks} in progress · {plural(p.repos, "repository", "repositories")}
              </p>
              <div>
                <Button
                  variant="outline"
                  size="sm"
                  render={<Link href={`/factory/projects/${p.id}`} aria-label={`Open ${p.name} overview`} />}
                  nativeButton={false}
                >
                  Open overview
                  <ArrowRightIcon data-icon="inline-end" />
                </Button>
              </div>
            </CardHeader>
          </Card>
        ))}
      </section>
    </div>
  );
}

export default function Factory() {
  return (
    <div className="mx-auto flex w-full max-w-5xl flex-1 flex-col gap-6">
      <h1 className="text-3xl font-semibold tracking-tight">Projects</h1>
      <Suspense fallback={<OverviewSkeleton />}>
        <Overview />
      </Suspense>
    </div>
  );
}
