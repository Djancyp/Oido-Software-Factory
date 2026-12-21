"use client";

import { PlusIcon } from "lucide-react";
import { useActionState } from "react";

import { addRepo } from "@/app/factory/actions";
import { Button } from "@/components/ui/button";
import { Field, FieldError, FieldLabel } from "@/components/ui/field";
import type { Repo } from "@/lib/auth";
import { NativeSelect, NativeSelectOptGroup, NativeSelectOption } from "@/components/ui/native-select";

// groups: [{ account, repos: [{ id, full_name, private }] }], already-added repos removed.
export function AddRepoForm({ projectId, groups }: { projectId: string; groups: { account: string; repos: Repo[] }[] }) {
  const [state, action, pending] = useActionState(addRepo, { error: null });
  const invalid = state.error ? true : undefined;

  return (
    <form action={action}>
      <input type="hidden" name="id" value={projectId} />
      <Field data-invalid={invalid} className="max-w-md">
        <FieldLabel htmlFor="repo">Add a repository</FieldLabel>
        <div className="flex gap-2">
          <NativeSelect
            id="repo"
            name="repo_id"
            required
            defaultValue=""
            aria-invalid={invalid}
            aria-describedby={invalid && "repo-error"}
            className="w-full"
          >
            <NativeSelectOption value="" disabled>
              Choose a repository
            </NativeSelectOption>
            {groups.map((g) => (
              <NativeSelectOptGroup key={g.account} label={g.account}>
                {g.repos.map((r) => (
                  <NativeSelectOption key={r.id} value={r.id}>
                    {r.full_name}
                    {r.private ? " (private)" : ""}
                  </NativeSelectOption>
                ))}
              </NativeSelectOptGroup>
            ))}
          </NativeSelect>
          <Button type="submit" disabled={pending}>
            <PlusIcon data-icon="inline-start" />
            {pending ? "Adding…" : "Add"}
          </Button>
        </div>
        <FieldError id="repo-error">{state.error}</FieldError>
      </Field>
    </form>
  );
}
