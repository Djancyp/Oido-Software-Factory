import { ExternalLinkIcon, LockIcon, Trash2Icon, XIcon } from "lucide-react";
import { notFound, redirect } from "next/navigation";

import { deleteProject, removeRepo } from "@/app/factory/actions";
import { AddRepoForm } from "@/components/factory/add-repo-form";
import { IssueSync } from "@/components/factory/issue-sync";
import { Button } from "@/components/ui/button";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { RepoLanguages, RepoMeta } from "@/components/factory/repo-stats";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemFooter,
  ItemGroup,
  ItemTitle,
} from "@/components/ui/item";
import { factory, getInstallations } from "@/lib/auth";

export const metadata = { title: "Project | Oido Software Factory" };

export default async function ProjectPage({ params }) {
  const { id } = await params;
  const [{ status, data }, installations] = await Promise.all([
    factory(`/projects/${encodeURIComponent(id)}`),
    getInstallations(),
  ]);
  if (status === 401) redirect("/");
  if (status === 404) notFound();
  const { project, repos } = data;

  const added = new Set(repos.map((r) => r.repo_id));
  const groups = (installations ?? [])
    .filter((i) => !i.suspended)
    .map((i) => ({ account: i.account_login, repos: i.repos.filter((r) => !added.has(r.id)) }))
    .filter((g) => g.repos.length > 0);

  return (
    <div className="mx-auto w-full max-w-4xl">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <h1 className="min-w-0 break-words text-3xl font-semibold tracking-tight">{project.name}</h1>
        <form action={deleteProject}>
          <input type="hidden" name="id" value={project.id} />
          <Button type="submit" variant="destructive">
            <Trash2Icon data-icon="inline-start" />
            Delete project
          </Button>
        </form>
      </div>

      <section aria-labelledby="repos-heading" className="mt-10">
        <h2 id="repos-heading" className="text-lg font-semibold">
          Repositories
        </h2>

        {repos.length === 0 ? (
          <Empty className="mt-4 border">
            <EmptyHeader>
              <EmptyTitle>No repositories in this project yet</EmptyTitle>
              <EmptyDescription>Add one below from the repositories you granted Oido.</EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : (
          <ItemGroup aria-label="Repositories in this project" className="mt-4">
            {repos.map((r) => (
              <Item key={r.repo_id} role="listitem" variant="outline">
                <ItemContent>
                  <ItemTitle>
                    <a href={`https://github.com/${r.full_name}`} className="hover:underline">
                      {r.full_name}
                    </a>
                    {r.private && (
                      <LockIcon className="size-3.5 text-muted-foreground" aria-label="Private" />
                    )}
                  </ItemTitle>
                  {r.description && <ItemDescription>{r.description}</ItemDescription>}
                  <RepoMeta repo={r} />
                </ItemContent>
                <ItemActions>
                  <form action={removeRepo}>
                    <input type="hidden" name="id" value={project.id} />
                    <input type="hidden" name="repo_id" value={r.repo_id} />
                    <Button type="submit" variant="ghost" size="sm" aria-label={`Remove ${r.full_name}`}>
                      <XIcon data-icon="inline-start" />
                      Remove
                    </Button>
                  </form>
                </ItemActions>
                <ItemFooter className="flex-col items-stretch gap-3">
                  <RepoLanguages languages={r.languages} />
                  <IssueSync projectId={project.id} repo={r} />
                </ItemFooter>
              </Item>
            ))}
          </ItemGroup>
        )}

        <div className="mt-6">
          {installations === null ? (
            <p className="text-sm text-muted-foreground">
              Repository access isn&apos;t set up on this server yet (no GitHub App configured).
            </p>
          ) : (
            <>
              {groups.length > 0 ? (
                <AddRepoForm projectId={project.id} groups={groups} />
              ) : (
                <p className="text-sm text-muted-foreground">
                  {installations.length === 0
                    ? "Install the GitHub App on the repositories you want Oido to work on."
                    : "Every repository you granted is already in this project."}
                </p>
              )}
              <Button
                variant={installations.length === 0 ? "default" : "outline"}
                className="mt-3"
                render={<a href="/api/github/install" />}
                nativeButton={false}
              >
                {installations.length === 0 ? "Install the GitHub App" : "Grant more repositories on GitHub"}
                <ExternalLinkIcon data-icon="inline-end" />
              </Button>
            </>
          )}
        </div>
      </section>
    </div>
  );
}
