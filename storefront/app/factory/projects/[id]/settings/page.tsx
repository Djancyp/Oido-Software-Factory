import { Trash2Icon } from "lucide-react";
import { notFound, redirect } from "next/navigation";

import { deleteProject } from "@/app/factory/actions";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { AgentTokens } from "@/components/factory/agent-tokens";
import { ProjectMembers } from "@/components/factory/project-members";
import { ProjectRepos } from "@/components/factory/project-repos";
import { AutoApprove } from "@/components/factory/auto-approve";
import { AutoMerge } from "@/components/factory/auto-merge";
import { FilingCaps } from "@/components/factory/filing-caps";
import { CheckCategories } from "@/components/factory/check-categories";
import { MainGate } from "@/components/factory/main-gate";
import { ProtectedPaths } from "@/components/factory/protected-paths";
import { ReleaseSettings } from "@/components/factory/release-settings";
import { TriageHints, TriageKey } from "@/components/factory/triage-settings";
import { WatchdogSettings } from "@/components/factory/watchdog-settings";
import { Accordion,AccordionContent, AccordionItem, AccordionTrigger } from "@/components/ui/accordion";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import type { Board } from "@/components/factory/board/model";
import { factory, getInstallations, getMe } from "@/lib/auth";
import type { AgentToken, Member, Project, ProjectRepo, TriageSettings } from "@/lib/types";

export const metadata = { title: "Project Settings | Oido Software Factory" };

export default async function SettingsPage({ params }: PageProps<"/factory/projects/[id]/settings">) {
  const { id } = await params;
  const base = `/projects/${encodeURIComponent(id)}`;
  const [proj, triage, board, installations, tokens, members, me] = await Promise.all([
    factory<{ project: Project; repos: ProjectRepo[] }>(base),
    factory<TriageSettings>(`${base}/triage`),
    factory<Board>(`${base}/board`),
    getInstallations(),
    factory<AgentToken[]>(`${base}/agent-tokens`),
    factory<Member[]>(`${base}/members`),
    getMe(),
  ]);
  if (proj.status === 401 || triage.status === 401) redirect("/");
  if (proj.status === 404 || triage.status === 404) notFound();
  const { project, repos } = proj.data!;
  const { available, enabled, auto_apply } = triage.data!;
  const statuses = (board.status === 200 && board.data?.statuses) || [];
  const tags = (board.status === 200 && board.data?.tags) || [];
  // Members see the team and their tokens; settings stay with the owner.
  const isOwner = project.owner_id === me?.id;

  return (
    <div className="mx-auto flex w-full max-w-4xl flex-col gap-10">
      <h1 className="text-3xl font-semibold tracking-tight">Project settings</h1>

      <Accordion multiple defaultValue={[isOwner ? "repos" : "members"]} className="rounded-lg border">
        <AccordionItem value="members" className="px-4">
          <AccordionTrigger className="text-lg font-semibold">Members</AccordionTrigger>
          <AccordionContent className="pt-2 pb-6">
            <ProjectMembers projectId={id} members={(members.status === 200 && members.data) || []} me={me?.id ?? ""} />
          </AccordionContent>
        </AccordionItem>

        {isOwner && (
          <AccordionItem value="repos" className="px-4">
            <AccordionTrigger className="text-lg font-semibold">Repositories</AccordionTrigger>
            <AccordionContent className="pt-2 pb-6">
              <ProjectRepos project={project} repos={repos} installations={installations} isOwner={isOwner} />
            </AccordionContent>
          </AccordionItem>
        )}

        {isOwner && (
          <AccordionItem value="release" className="px-4">
            <AccordionTrigger className="text-lg font-semibold">Release</AccordionTrigger>
            <AccordionContent className="flex flex-col gap-4 pt-2 pb-6">
              <p className="text-sm text-muted-foreground">
                Merged isn&apos;t released. Choose when a task&apos;s GitHub issue closes, and which column each deploy
                environment moves tasks to. Mark the column merged PRs land in from its column settings on the board.
              </p>
              <ReleaseSettings projectId={id} closeOn={project.close_on ?? "merge"} statuses={statuses} />
            </AccordionContent>
          </AccordionItem>
        )}

        {isOwner && (
          <AccordionItem value="triage" className="px-4">
            <AccordionTrigger className="text-lg font-semibold">Ticket triage</AccordionTrigger>
            <AccordionContent className="flex flex-col gap-8 pt-2 pb-6">
              <div className="flex flex-col gap-4">
                <p className="text-sm text-muted-foreground">
                  New tasks, including imported GitHub issues, get a column, tags and a priority, sure duplicates and
                  entries that aren't tickets at all ("test", "asdf") are archived. Clear answers are applied (each run
                  can be undone from the task); unsure ones show up as suggestions. Triage only fills blanks: it never
                  changes a priority you set, moves a task you started or removes a tag.
                </p>
                {!available ? (
                  <Empty className="border">
                    <EmptyHeader>
                      <EmptyTitle>Triage isn&apos;t set up on this server</EmptyTitle>
                      <EmptyDescription>
                        The server needs TRIAGE_KEY_FILE before project keys can be stored.
                      </EmptyDescription>
                    </EmptyHeader>
                  </Empty>
                ) : (
                  <TriageKey projectId={id} enabled={enabled} autoApply={auto_apply} />
                )}
              </div>

              {available && (
                <>
                  <section aria-labelledby="columns-heading" className="flex flex-col gap-4">
                    <div>
                      <h3 id="columns-heading" className="text-base font-semibold">
                        Columns triage can sort into
                      </h3>
                      <p className="text-sm text-muted-foreground">
                        Describe which tickets belong in a column. Only columns with a description are used. Done
                        columns are never used: moving a task there would close its GitHub issue.
                      </p>
                    </div>
                    <TriageHints
                      projectId={id}
                      kind="status"
                      items={statuses.map((s) => ({
                        ...s,
                        disabled: s.category === "done" ? "done column" : undefined,
                      }))}
                    />
                  </section>
                  <section aria-labelledby="tags-heading" className="flex flex-col gap-4">
                    <div>
                      <h3 id="tags-heading" className="text-base font-semibold">
                        Tags triage can add
                      </h3>
                      <p className="text-sm text-muted-foreground">
                        Describe when a tag applies. Only tags with a description are added. On synced tasks, tags are
                        GitHub labels.
                      </p>
                    </div>
                    {tags.length ? (
                      <TriageHints projectId={id} kind="tag" items={tags} />
                    ) : (
                      <p className="text-sm text-muted-foreground">
                        No tags yet. Create them from a task on the board.
                      </p>
                    )}
                  </section>
                </>
              )}
            </AccordionContent>
          </AccordionItem>
        )}

        <AccordionItem value="agents" className="px-4">
          <AccordionTrigger className="text-lg font-semibold">Agents</AccordionTrigger>
          <AccordionContent className="flex flex-col gap-4 pt-2 pb-6">
            <p className="text-sm text-muted-foreground">
              Agents run on each member&apos;s own computer and take tasks from columns marked for agents (column
              settings on the board). A refining agent takes tasks from a Refine column, writes the spec and moves them
              to the first coding column. A coding agent takes the next ready task: unblocked, with a priority, marked
              actionable and with no open triage suggestions. Claimed tasks move to the first in-progress column;
              finished ones move to the next one (for example Review), never straight to Done.
            </p>
            <p className="text-sm text-muted-foreground">
              To run one: build <code className="font-mono">osf</code> (<code className="font-mono">make -C factory osf</code>),
              then <code className="font-mono">osf login --url https://&lt;domain&gt;/api/factory --token &lt;token&gt;</code> and,
              in your checkout, <code className="font-mono">claude mcp add osf -- osf mcp</code>. Or drive it by hand with{" "}
              <code className="font-mono">osf next</code>.
            </p>
            <AgentTokens projectId={id} tokens={(tokens.status === 200 && tokens.data) || []} isOwner={isOwner} />
            {isOwner && <ProtectedPaths projectId={id} paths={project.protected_paths ?? []} />}
            {isOwner && <AutoApprove projectId={id} enabled={project.auto_approve} />}
            {isOwner && <MainGate projectId={id} enabled={project.main_gate ?? true} />}
            {isOwner && <CheckCategories projectId={id} categories={project.check_categories ?? {}} />}
            {isOwner && <AutoMerge projectId={id} project={project} />}
            {isOwner && <FilingCaps projectId={id} project={project} />}
            {isOwner && project.watchdog && <WatchdogSettings projectId={id} watchdog={project.watchdog} />}
          </AccordionContent>
        </AccordionItem>

        {isOwner && (
          <AccordionItem value="danger" className="px-4">
            <AccordionTrigger className="text-lg font-semibold text-destructive">Delete project</AccordionTrigger>
            <AccordionContent className="flex flex-col gap-4 pt-2 pb-6">
              <p className="text-sm text-muted-foreground">Removes the project, its board and its tasks.</p>
              <div>
                <ConfirmDialog
                  trigger={
                    <>
                      <Trash2Icon data-icon="inline-start" />
                      Delete project
                    </>
                  }
                  title={`Delete “${project.name}”?`}
                  description="Its board, tasks, members and agent tokens are deleted with it. Linked GitHub repositories and issues are not touched."
                  confirmLabel="Delete project"
                  confirmText={project.key}
                  action={deleteProject}
                >
                  <input type="hidden" name="id" value={project.id} />
                </ConfirmDialog>
              </div>
            </AccordionContent>
          </AccordionItem>
        )}
      </Accordion>
    </div>
  );
}
