"use client";

import { PlusIcon } from "lucide-react";
import { useActionState } from "react";

import { createProject } from "@/app/factory/actions";
import { Button } from "@/components/ui/button";
import { Field, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";

export function CreateProjectForm() {
  const [state, action, pending] = useActionState(createProject, { name: "", error: null });
  const invalid = state.error ? true : undefined;

  return (
    <form action={action}>
      <Field data-invalid={invalid} className="max-w-md">
        <FieldLabel htmlFor="project-name">New project</FieldLabel>
        <div className="flex gap-2">
          <Input
            id="project-name"
            name="name"
            required
            maxLength={100}
            defaultValue={state.name}
            placeholder="e.g. Checkout redesign"
            aria-invalid={invalid}
            aria-describedby={invalid && "project-name-error"}
          />
          <Button type="submit" disabled={pending}>
            <PlusIcon data-icon="inline-start" />
            {pending ? "Creating…" : "Create"}
          </Button>
        </div>
        <FieldError id="project-name-error">{state.error}</FieldError>
      </Field>
    </form>
  );
}
