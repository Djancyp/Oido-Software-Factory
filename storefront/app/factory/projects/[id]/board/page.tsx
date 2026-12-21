import { notFound, redirect } from "next/navigation";

import { Board } from "@/components/factory/board/board";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import type { Board as BoardData, TaskDetail, TaskTriage } from "@/components/factory/board/model";
import { factory, getMe } from "@/lib/auth";
import type { Member, Project, ProjectRepo } from "@/lib/types";

export const metadata = { title: "Project Board | Oido Software Factory" };

export default async function BoardPage({ params, searchParams }: PageProps<"/factory/projects/[id]/board">) {
  const [{ id }, sp] = await Promise.all([params, searchParams]);
  const base = `/projects/${encodeURIComponent(id)}`;
  const taskRef = typeof sp.task === "string" ? sp.task : null;
  const [{ status, data }, task, proj, members, me] = await Promise.all([
    factory<BoardData>(`${base}/board${sp.archived === "1" ? "?archived=1" : ""}`),
    // detail sheet (?task=OSF-42): full task incl. description; 404 → sheet shows "not found"
    taskRef ? factory<Omit<TaskDetail, "triage">>(`${base}/tasks/${encodeURIComponent(taskRef)}`) : null,
    factory<{ project: Project; repos: ProjectRepo[] }>(base), // repos: which sync issues (for "Create issue in…")
    factory<Member[]>(`${base}/members`), // assignee picker, filter and card avatars
    getMe(),
  ]);
  if (status === 401) redirect("/");
  if (status === 404) notFound();
  // latest triage run + pending job for the open task (ignored if triage is off)
  const triage =
    task?.status === 200 && data?.triage?.enabled ? await factory<TaskTriage>(`${base}/tasks/${task.data!.id}/triage`) : null;
  if (status === 409) {
    return (
      <Empty className="mx-auto w-full max-w-4xl border">
        <EmptyHeader>
          <EmptyTitle>This board is too large to show</EmptyTitle>
          <EmptyDescription>It has more than 5,000 open tasks. Archive or delete some to continue.</EmptyDescription>
        </EmptyHeader>
      </Empty>
    );
  }
  return (
    <Board
      board={data!}
      members={(members.status === 200 && members.data) || []}
      me={me?.id ?? ""}
      syncedRepos={((proj.status === 200 && proj.data?.repos) || []).filter((r) => r.issues_sync).map((r) => ({ id: r.repo_id, name: r.full_name }))}
      openTask={
        task && taskRef
          ? task.status === 200
            ? { ...task.data!, triage: triage?.status === 200 ? triage.data : null }
            : { notFound: taskRef }
          : null
      }
    />
  );
}
