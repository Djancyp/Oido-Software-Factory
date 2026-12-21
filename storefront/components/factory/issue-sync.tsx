"use client";

import { CircleAlertIcon, RefreshCwIcon } from "lucide-react";
import { useState, useTransition } from "react";

import { resyncRepo, setIssuesSync } from "@/app/factory/actions";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Switch } from "@/components/ui/switch";
import type { ActionResult, ProjectRepo } from "@/lib/types";

const ago = (iso: string) => {
  const s = Math.round((Date.now() - Date.parse(iso)) / 1000);
  if (s < 90) return "just now";
  if (s < 5400) return `${Math.round(s / 60)} min ago`;
  if (s < 129600) return `${Math.round(s / 3600)} h ago`;
  return new Date(iso).toLocaleDateString();
};

// Per-repo switch: sync this repo's GitHub issues with the project board.
export function IssueSync({ projectId, repo }: { projectId: string; repo: ProjectRepo }) {
  const [pending, start] = useTransition();
  const [error, setError] = useState<string | null>(null);
  const id = `issues-sync-${repo.repo_id}`;
  const run = (fn: () => Promise<ActionResult>) =>
    start(async () => {
      setError(null);
      const res = await fn();
      if (res?.error) setError(res.error);
    });

  const status = !repo.issues_sync
    ? "Issues stay on GitHub only."
    : repo.issues_synced_at
      ? `Synced with the board ${ago(repo.issues_synced_at)}.`
      : repo.issues_sync_error
        ? "Not synced yet."
        : "Importing open issues…";

  return (
    <Field orientation="horizontal" data-invalid={error || repo.issues_sync_error ? true : undefined} className="items-start">
      <Switch
        id={id}
        checked={repo.issues_sync}
        disabled={pending}
        onCheckedChange={(on) => run(() => setIssuesSync(projectId, repo.repo_id, on))}
        aria-describedby={`${id}-desc`}
      />
      <div className="flex min-w-0 flex-1 flex-col gap-1">
        <FieldLabel htmlFor={id} className="font-normal">
          Sync issues with the board
        </FieldLabel>
        <FieldDescription id={`${id}-desc`}>
          {pending ? "Saving…" : status}
          {repo.issues_sync && " Title, description, labels and open/closed sync both ways; a change on GitHub wins."}
        </FieldDescription>
        {repo.issues_sync_error && (
          <FieldError className="flex items-start gap-1.5">
            <CircleAlertIcon className="mt-0.5 size-3.5 shrink-0" aria-hidden />
            {repo.issues_sync_error}
          </FieldError>
        )}
        <FieldError>{error}</FieldError>
      </div>
      {repo.issues_sync && (
        <Button
          variant="ghost"
          size="sm"
          disabled={pending}
          onClick={() => run(() => resyncRepo(projectId, repo.repo_id))}
          aria-label={`Resync issues of ${repo.full_name}`}
        >
          <RefreshCwIcon data-icon="inline-start" />
          Resync
        </Button>
      )}
    </Field>
  );
}
