import { notFound, redirect } from "next/navigation";

import { Board } from "@/components/factory/board/board";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { factory } from "@/lib/auth";

export const metadata = { title: "Project Board | Oido Software Factory" };

export default async function BoardPage({ params, searchParams }) {
  const [{ id }, sp] = await Promise.all([params, searchParams]);
  const base = `/projects/${encodeURIComponent(id)}`;
  const taskRef = typeof sp.task === "string" ? sp.task : null;
  const [{ status, data }, task, proj] = await Promise.all([
    factory(`${base}/board${sp.archived === "1" ? "?archived=1" : ""}`),
    // detail sheet (?task=OSF-42): full task incl. description; 404 → sheet shows "not found"
    taskRef ? factory(`${base}/tasks/${encodeURIComponent(taskRef)}`) : null,
    factory(base), // repos: which sync issues (for "Create issue in…")
  ]);
  if (status === 401) redirect("/");
  if (status === 404) notFound();
  // latest triage run + pending job for the open task (ignored if triage is off)
  const triage = task?.status === 200 && data.triage?.enabled ? await factory(`${base}/tasks/${task.data.id}/triage`) : null;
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
      board={data}
      syncedRepos={(proj.status === 200 ? proj.data.repos : []).filter((r) => r.issues_sync).map((r) => ({ id: r.repo_id, name: r.full_name }))}
      openTask={task && (task.status === 200 ? { ...task.data, triage: triage?.status === 200 ? triage.data : null } : { notFound: taskRef })}
    />
  );
}
