import { ExternalLinkIcon, LockIcon, XIcon } from "lucide-react";

import { removeRepo } from "@/app/factory/actions";
import { AddRepoForm } from "@/components/factory/add-repo-form";
import { BaseBranch } from "@/components/factory/base-branch";
import { IssueSync } from "@/components/factory/issue-sync";
import { RepoLanguages, RepoMeta } from "@/components/factory/repo-stats";
import { Button } from "@/components/ui/button";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemFooter,
  ItemGroup,
  ItemTitle,
} from "@/components/ui/item";
import type { Installation } from "@/lib/auth";
import type { Project, ProjectRepo } from "@/lib/types";

// Project repositories: list, issue sync, add/remove. installations: null = no GitHub App on this server.
export function ProjectRepos({
  project,
  repos,
  installations,
  isOwner,
}: {
  project: Pick<Project, "id">;
  repos: ProjectRepo[];
  installations: Installation[] | null;
  isOwner: boolean;
}) {
  const added = new Set(repos.map((r) => r.repo_id));
  const groups = (installations ?? [])
    .filter((i) => !i.suspended)
    .map((i) => ({ account: i.account_login, repos: i.repos.filter((r) => !added.has(r.id)) }))
    .filter((g) => g.repos.length > 0);

  return (
    <div>
      {repos.length === 0 ? (
        <Empty className="border">
          <EmptyHeader>
            <EmptyTitle>No repositories in this project yet</EmptyTitle>
            <EmptyDescription>Add one below from the repositories you granted Oido.</EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : (
        <ItemGroup aria-label="Repositories in this project">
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
                {isOwner && <BaseBranch projectId={project.id} repo={r} />}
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
    </div>
  );
}
