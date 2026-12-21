"use client";

import { CheckIcon } from "lucide-react";
import { useActionState } from "react";

import { approveLogin, denyLogin } from "@/app/connect/actions";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import type { Project } from "@/lib/types";

export function ApproveForm({
  code,
  projects,
  defaultName,
}: {
  code: string;
  projects: Pick<Project, "id" | "name" | "key">[];
  defaultName: string;
}) {
  const [state, action, pending] = useActionState(approveLogin, {});

  if (state.done) {
    return (
      <p role="status" className="flex items-center gap-2 text-sm">
        <CheckIcon className="size-4" />
        Approved. Go back to your terminal: osf finishes signing in by itself.
      </p>
    );
  }

  const invalid = state.error ? true : undefined;
  return (
    <form action={action}>
      <input type="hidden" name="code" value={code} />
      <FieldGroup>
        <Field>
          <FieldLabel htmlFor="connect-project">Project</FieldLabel>
          <NativeSelect id="connect-project" name="project_id" required defaultValue={projects[0]?.id} className="w-full">
            {projects.map((p) => (
              <NativeSelectOption key={p.id} value={p.id}>
                {p.name} ({p.key})
              </NativeSelectOption>
            ))}
          </NativeSelect>
          <FieldDescription>The agent will work tickets of this project, as you.</FieldDescription>
        </Field>
        <Field data-invalid={invalid}>
          <FieldLabel htmlFor="connect-name">Token name</FieldLabel>
          <Input
            id="connect-name"
            name="name"
            required
            maxLength={50}
            defaultValue={defaultName}
            aria-invalid={invalid}
            aria-describedby={invalid && "connect-error"}
          />
          <FieldDescription>Shown on the board next to your name. Revoke it any time in Project Settings → Agents.</FieldDescription>
          <FieldError id="connect-error">{state.error}</FieldError>
        </Field>
        <div className="flex gap-2">
          <Button type="submit" disabled={pending}>
            {pending ? "Approving…" : "Approve"}
          </Button>
          <Button type="submit" variant="outline" formAction={denyLogin} formNoValidate disabled={pending}>
            Deny
          </Button>
        </div>
      </FieldGroup>
    </form>
  );
}
