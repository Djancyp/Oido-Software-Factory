"use client";

import { useState, useTransition } from "react";

import { setBaseBranch } from "@/app/factory/actions";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import type { ProjectRepo } from "@/lib/types";

// Per-repo text input: the branch agent PRs target. Empty clears it (→ the repo's default branch).
// defaultBranch: the repo's GitHub default branch when known, shown as the placeholder.
export function BaseBranch({
  projectId,
  repo,
  defaultBranch,
}: {
  projectId: string;
  repo: ProjectRepo;
  defaultBranch?: string | null;
}) {
  const [pending, start] = useTransition();
  const [error, setError] = useState<string | null>(null);
  const [value, setValue] = useState(repo.base_branch ?? "");
  const id = `base-branch-${repo.repo_id}`;
  const dirty = value.trim() !== (repo.base_branch ?? "");

  const save = (e: React.FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    start(async () => {
      setError(null);
      const res = await setBaseBranch(projectId, repo.repo_id, value);
      if (res?.error) setError(res.error);
      else setValue(value.trim());
    });
  };

  return (
    <form onSubmit={save}>
      <Field data-invalid={error ? true : undefined}>
        <FieldLabel htmlFor={id}>PR base branch</FieldLabel>
        <div className="flex gap-2">
          <Input
            id={id}
            name="base_branch"
            value={value}
            onChange={(e) => setValue(e.target.value)}
            placeholder={defaultBranch || "default branch"}
            disabled={pending}
            aria-invalid={error ? true : undefined}
            aria-describedby={`${id}-desc`}
            autoComplete="off"
            spellCheck={false}
          />
          <Button type="submit" variant="outline" disabled={pending || !dirty}>
            {pending ? "Saving…" : "Save"}
          </Button>
        </div>
        <FieldDescription id={`${id}-desc`}>
          Agent PRs in this repository target this branch; leave empty for the default branch. Automerge only merges
          PRs into it.
        </FieldDescription>
        <FieldError>{error}</FieldError>
      </Field>
    </form>
  );
}
