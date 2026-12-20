import { Trash2Icon } from "lucide-react";
import { notFound, redirect } from "next/navigation";

import { deleteProject } from "@/app/factory/actions";
import { AgentTokens } from "@/components/factory/agent-tokens";
import { ProjectRepos } from "@/components/factory/project-repos";
import { TriageHints, TriageKey } from "@/components/factory/triage-settings";
import { Button } from "@/components/ui/button";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { factory, getInstallations } from "@/lib/auth";

export const metadata = { title: "Project Settings | Oido Software Factory" };

export default async function SettingsPage({ params }) {
  const { id } = await params;
  const base = `/projects/${encodeURIComponent(id)}`;
  const [proj, triage, board, installations, tokens] = await Promise.all([
    factory(base),
    factory(`${base}/triage`),
    factory(`${base}/board`),
    getInstallations(),
    factory(`${base}/agent-tokens`),
  ]);
  if (proj.status === 401 || triage.status === 401) redirect("/");
  if (proj.status === 404 || triage.status === 404) notFound();
  const { project, repos } = proj.data;
  const { available, enabled, auto_apply } = triage.data;
  const statuses = board.status === 200 ? board.data.statuses : [];
  const tags = board.status === 200 ? board.data.tags : [];

  return (
    <div className="mx-auto flex w-full max-w-4xl flex-col gap-10">
      <h1 className="text-3xl font-semibold tracking-tight">Project settings</h1>

      <ProjectRepos project={project} repos={repos} installations={installations} />

      <section aria-labelledby="triage-heading" className="flex flex-col gap-4">
        <div>
          <h2 id="triage-heading" className="text-lg font-semibold">
            Ticket triage
          </h2>
          <p className="text-sm text-muted-foreground">
            New tasks, including imported GitHub issues, get a column, tags and a priority, sure duplicates and
            entries that aren't tickets at all ("test", "asdf") are archived. Clear answers are applied (each run can be undone from the task); unsure ones show up
            as suggestions. Triage only fills blanks: it never changes a priority you set, moves a task you
            started or removes a tag.
          </p>
        </div>
        {!available ? (
          <Empty className="border">
            <EmptyHeader>
              <EmptyTitle>Triage isn&apos;t set up on this server</EmptyTitle>
              <EmptyDescription>The server needs TRIAGE_KEY_FILE before project keys can be stored.</EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : (
          <TriageKey projectId={id} enabled={enabled} autoApply={auto_apply} />
        )}
      </section>

      {available && (
        <>
          <section aria-labelledby="columns-heading" className="flex flex-col gap-4">
            <div>
              <h2 id="columns-heading" className="text-base font-semibold">
                Columns triage can sort into
              </h2>
              <p className="text-sm text-muted-foreground">
                Describe which tickets belong in a column. Only columns with a description are used. Done columns
                are never used: moving a task there would close its GitHub issue.
              </p>
            </div>
            <TriageHints
              projectId={id}
              kind="status"
              items={statuses.map((s) => ({ ...s, disabled: s.category === "done" ? "done column" : null }))}
            />
          </section>
          <section aria-labelledby="tags-heading" className="flex flex-col gap-4">
            <div>
              <h2 id="tags-heading" className="text-base font-semibold">
                Tags triage can add
              </h2>
              <p className="text-sm text-muted-foreground">
                Describe when a tag applies. Only tags with a description are added. On synced tasks, tags are
                GitHub labels.
              </p>
            </div>
            {tags.length ? (
              <TriageHints projectId={id} kind="tag" items={tags} />
            ) : (
              <p className="text-sm text-muted-foreground">No tags yet. Create them from a task on the board.</p>
            )}
          </section>
        </>
      )}

      <section aria-labelledby="agents-heading" className="flex flex-col gap-4">
        <div>
          <h2 id="agents-heading" className="text-lg font-semibold">
            Agents
          </h2>
          <p className="text-sm text-muted-foreground">
            Coding agents take the next ready task from columns marked for agents (column settings on the board). A
            task is ready when it&apos;s unblocked, has a priority, is marked actionable and has no open triage
            suggestions. Claimed tasks move to the first in-progress column; finished ones move to the next one
            (for example Review), never straight to Done.
          </p>
        </div>
        <AgentTokens projectId={id} tokens={tokens.status === 200 ? tokens.data : []} />
      </section>

      <section aria-labelledby="danger-heading" className="flex flex-col gap-4">
        <div>
          <h2 id="danger-heading" className="text-lg font-semibold">
            Delete project
          </h2>
          <p className="text-sm text-muted-foreground">Removes the project, its board and its tasks.</p>
        </div>
        <form action={deleteProject}>
          <input type="hidden" name="id" value={project.id} />
          <Button type="submit" variant="destructive">
            <Trash2Icon data-icon="inline-start" />
            Delete project
          </Button>
        </form>
      </section>
    </div>
  );
}
