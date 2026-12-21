"use client";

import { useState, useTransition } from "react";

import { addComment } from "@/app/factory/projects/[id]/board/actions";
import { Button } from "@/components/ui/button";
import { Field, FieldError, FieldLabel } from "@/components/ui/field";
import { Textarea } from "@/components/ui/textarea";

import { markdown } from "./markdown";
import type { Comment } from "./model";

// A task's discussion, oldest first. Agents get it with their claim.
export function Comments({ projectId, taskId, comments }: { projectId: string; taskId: string; comments: Comment[] }) {
  const [draft, setDraft] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [pending, startTransition] = useTransition();
  const send = () => {
    if (!draft.trim() || pending) return;
    startTransition(async () => {
      setError(null);
      const res = await addComment(projectId, taskId, draft);
      if (res.error) setError(res.error);
      else setDraft(""); // kept on failure, so nothing typed is lost
    });
  };

  return (
    <Field>
      <FieldLabel htmlFor="task-comment">Comments</FieldLabel>
      {comments.length > 0 && (
        <ul className="flex flex-col gap-3 text-sm" aria-label="Comments">
          {comments.map((c) => (
            <li key={c.id} className="flex flex-col gap-1 rounded-md border p-3">
              <span>
                <span className="font-medium">{c.author_name}</span>
                <span className="text-muted-foreground">
                  {c.author_kind === "agent" && " · agent"} ·{" "}
                  {new Date(c.created_at).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" })}
                </span>
              </span>
              <div className="markdown">{markdown(c.body)}</div>
            </li>
          ))}
        </ul>
      )}
      <Textarea
        id="task-comment"
        value={draft}
        maxLength={10000}
        rows={3}
        placeholder="Add a comment… (Markdown, Ctrl+Enter to send)"
        onChange={(e) => setDraft(e.currentTarget.value)}
        onKeyDown={(e) => e.key === "Enter" && (e.ctrlKey || e.metaKey) && send()}
      />
      {error && <FieldError role="alert">{error}</FieldError>}
      <Button size="sm" className="self-end" disabled={pending || !draft.trim()} onClick={send}>
        {pending ? "Sending…" : "Comment"}
      </Button>
    </Field>
  );
}
