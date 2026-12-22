"use client";

import { GitMergeIcon } from "lucide-react";
import { useState, useTransition } from "react";

import { setAutoMerge } from "@/app/factory/projects/[id]/board/actions";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from "@/components/ui/field";
import {
  NativeSelect,
  NativeSelectOption,
} from "@/components/ui/native-select";
import { Switch } from "@/components/ui/switch";
import type { Project } from "@/lib/types";

// Owner setting (OSF-30, pipeline.md ADR-P05): the factory merges a task's PR
// once every criterion holds. Off by default.
export function AutoMerge({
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
      // Uncontrolled fields: remount when the saved settings change, so defaults track the server.
      key={`${project.auto_merge_enabled}|${project.auto_merge_require_approval}|${project.auto_merge_max_blast}|${project.auto_merge_method}`}
      onSubmit={(e) => {
        e.preventDefault();
        const f = new FormData(e.currentTarget);
        start(async () => {
          setError(null);
          setSaved(false);
          const res = await setAutoMerge(projectId, {
            enabled: f.get("enabled") === "on",
            max_blast_radius: String(f.get("max_blast_radius")),
            require_approval: f.get("require_approval") === "on",
            method: String(f.get("method")),
          });
          if (res.error) setError(res.error);
          else setSaved(true);
        });
      }}
    >
      <Field data-invalid={error ? true : undefined}>
        <div className="flex items-center gap-3">
          <Switch
            id="auto-merge"
            name="enabled"
            defaultChecked={project.auto_merge_enabled}
            aria-describedby="auto-merge-desc"
          />
          <FieldLabel htmlFor="auto-merge">Auto-merge</FieldLabel>
        </div>
        <FieldDescription id="auto-merge-desc">
          The factory merges a task&apos;s PR when: its tasks are within the
          blast radius below and have predicted paths, every changed file is
          inside those paths and outside the protected paths, the PR isn&apos;t
          a draft and targets the default branch, every check run on the head
          commit passed (at least one), and no reviewer&apos;s latest review
          asks for changes.
        </FieldDescription>
        <div className="grid gap-3 sm:grid-cols-2">
          <div className="grid gap-1">
            <FieldLabel htmlFor="auto-merge-blast">
              Highest blast radius
            </FieldLabel>
            <NativeSelect
              id="auto-merge-blast"
              name="max_blast_radius"
              defaultValue={project.auto_merge_max_blast}
            >
              <NativeSelectOption value="low">Low</NativeSelectOption>
              <NativeSelectOption value="medium">Medium</NativeSelectOption>
              <NativeSelectOption value="high">High</NativeSelectOption>
            </NativeSelect>
          </div>
          <div className="grid gap-1">
            <FieldLabel htmlFor="auto-merge-method">Merge method</FieldLabel>
            <NativeSelect
              id="auto-merge-method"
              name="method"
              defaultValue={project.auto_merge_method}
            >
              <NativeSelectOption value="squash">Squash</NativeSelectOption>
              <NativeSelectOption value="merge">
                Merge commit
              </NativeSelectOption>
              <NativeSelectOption value="rebase">Rebase</NativeSelectOption>
            </NativeSelect>
          </div>
        </div>
        <div className="flex items-center gap-2">
          <Checkbox
            id="auto-merge-approval"
            name="require_approval"
            defaultChecked={project.auto_merge_require_approval}
          />
          <FieldLabel htmlFor="auto-merge-approval">
            Require an approving review from someone other than the author
          </FieldLabel>
        </div>
        <FieldError>{error}</FieldError>
        <div className="flex items-center gap-3">
          <Button type="submit" variant="outline" disabled={pending}>
            <GitMergeIcon data-icon="inline-start" />
            Save auto-merge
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
