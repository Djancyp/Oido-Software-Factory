"use client";

import { ListPlusIcon } from "lucide-react";
import { useState, useTransition } from "react";

import { setFilingCaps } from "@/app/factory/projects/[id]/board/actions";
import { Button } from "@/components/ui/button";
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import type { Project } from "@/lib/types";

// Owner setting (agent-queue.md ADR-Q06): follow-ups agents may file per 24
// hours, per token and across all of the project's tokens.
export function FilingCaps({
  projectId,
  project,
}: {
  projectId: string;
  project: Project;
}) {
  const [pending, start] = useTransition();
  const [error, setError] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        const f = new FormData(e.currentTarget);
        start(async () => {
          setError(null);
          setSaved(false);
          const res = await setFilingCaps(projectId, {
            per_token: Number(f.get("per_token")),
            per_project: Number(f.get("per_project")),
          });
          if (res.error) setError(res.error);
          else setSaved(true);
        });
      }}
    >
      <Field data-invalid={error ? true : undefined}>
        <FieldLabel>Follow-up limits</FieldLabel>
        <FieldDescription id="filing-caps-desc">
          How many follow-up tasks agents may file in 24 hours, including
          split parts. Past either limit the agent is told when it can file
          again. Each token stays under its own limit, and all tokens together
          under the project limit.
        </FieldDescription>
        <div className="grid gap-3 sm:grid-cols-2">
          <div className="grid gap-1">
            <FieldLabel htmlFor="filing-per-token">Per token</FieldLabel>
            <Input
              id="filing-per-token"
              name="per_token"
              type="number"
              min={1}
              max={2000}
              required
              defaultValue={project.filing_per_token}
              aria-describedby="filing-caps-desc"
            />
          </div>
          <div className="grid gap-1">
            <FieldLabel htmlFor="filing-per-project">Per project</FieldLabel>
            <Input
              id="filing-per-project"
              name="per_project"
              type="number"
              min={1}
              max={2000}
              required
              defaultValue={project.filing_per_project}
              aria-describedby="filing-caps-desc"
            />
          </div>
        </div>
        <FieldError>{error}</FieldError>
        <div className="flex items-center gap-3">
          <Button type="submit" variant="outline" disabled={pending}>
            <ListPlusIcon data-icon="inline-start" />
            Save follow-up limits
          </Button>
          {saved && (
            <span role="status" className="text-sm text-muted-foreground">
              Saved.
            </span>
          )}
        </div>
      </Field>
    </form>
  );
}
