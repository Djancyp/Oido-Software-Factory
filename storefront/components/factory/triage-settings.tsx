"use client";

import { KeyRoundIcon, SparklesIcon } from "lucide-react";
import { useState, useTransition } from "react";

import {
  deleteTriageKey,
  setStatusHint,
  setTagHint,
  setTriageAutoApply,
  setTriageKey,
  triageUntriaged,
} from "@/app/factory/projects/[id]/board/actions";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import type { ActionResult } from "@/lib/types";

function useRun() {
  const [pending, start] = useTransition();
  const [error, setError] = useState<string | null>(null);
  const run = (fn: () => Promise<ActionResult>) =>
    start(async () => {
      setError(null);
      const res = await fn();
      if (res?.error) setError(res.error);
    });
  return { pending, error, run, setError };
}

// TypeSafe key: write-only. Shows "configured", never the key.
export function TriageKey({ projectId, enabled, autoApply }: { projectId: string; enabled: boolean; autoApply: boolean }) {
  const { pending, error, run } = useRun();
  const [notice, setNotice] = useState<string | null>(null);
  return (
    <FieldGroup>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          const form = e.currentTarget;
          const key = String(new FormData(form).get("key") ?? "").trim();
          if (!key) return;
          run(async () => {
            const res = await setTriageKey(projectId, key);
            if (!res.error) form.reset();
            return res;
          });
        }}
      >
        <Field data-invalid={error ? true : undefined}>
          <FieldLabel htmlFor="triage-key">TypeSafe API key</FieldLabel>
          <div className="flex gap-2">
            <Input
              id="triage-key"
              name="key"
              type="password"
              autoComplete="off"
              spellCheck={false}
              placeholder={enabled ? "•••••••• (saved — paste a new one to replace it)" : "Paste your key"}
              aria-describedby="triage-key-desc"
              aria-invalid={error ? true : undefined}
            />
            <Button type="submit" disabled={pending}>
              <KeyRoundIcon data-icon="inline-start" />
              {pending ? "Checking…" : "Save key"}
            </Button>
          </div>
          <FieldDescription id="triage-key-desc">
            {enabled
              ? "Triage is on: new tasks are triaged as they arrive. Requests are billed to this key."
              : "Triage is off. With a key, new tasks are sorted automatically and billed to it."}{" "}
            The key is checked with TypeSafe, stored encrypted and never shown again.
          </FieldDescription>
          <FieldError>{error}</FieldError>
        </Field>
      </form>
      {enabled && <AutoApply projectId={projectId} on={autoApply} />}
      {enabled && (
        <div className="flex flex-wrap items-center gap-2">
          <Button
            variant="outline"
            disabled={pending}
            onClick={() =>
              run(async () => {
                const res = await triageUntriaged(projectId);
                if (!res.error) setNotice(res.queued ? `${res.queued} open tasks queued for triage.` : "Every open task is already triaged.");
                return res;
              })
            }
          >
            <SparklesIcon data-icon="inline-start" />
            Triage untriaged tasks
          </Button>
          <Button variant="ghost" className="text-destructive" disabled={pending} onClick={() => run(() => deleteTriageKey(projectId))}>
            Remove key
          </Button>
          <p role="status" className="text-sm text-muted-foreground">
            {notice}
          </p>
        </div>
      )}
    </FieldGroup>
  );
}

// One textarea per column / tag; saves on blur. Empty = not a triage target.
export function TriageHints({
  projectId,
  kind,
  items,
}: {
  projectId: string;
  kind: "status" | "tag";
  items: { id: string; name: string; color: string; triage_hint: string | null; disabled?: string }[];
}) {
  const { pending, error, run } = useRun();
  const save = kind === "status" ? setStatusHint : setTagHint;
  return (
    <FieldGroup className="gap-4">
      {error && <FieldError role="alert">{error}</FieldError>}
      {items.map((it) => {
        const id = `hint-${kind}-${it.id}`;
        return (
          <Field key={it.id}>
            <FieldLabel htmlFor={id} className="flex items-center gap-2">
              <span className="size-2 rounded-full" style={{ backgroundColor: it.color }} aria-hidden />
              {it.name}
              {it.disabled && <span className="font-normal text-muted-foreground">({it.disabled})</span>}
            </FieldLabel>
            <Textarea
              id={id}
              rows={2}
              maxLength={500}
              disabled={pending || Boolean(it.disabled)}
              defaultValue={it.triage_hint ?? ""}
              placeholder={
                kind === "status"
                  ? "e.g. The report is missing steps to reproduce or the expected result"
                  : "e.g. Something that used to work is broken"
              }
              onBlur={(e) => {
                const v = e.currentTarget.value.trim();
                if (v !== (it.triage_hint ?? "")) run(() => save(projectId, it.id, v));
              }}
            />
          </Field>
        );
      })}
    </FieldGroup>
  );
}

// Off: triage never changes a task itself; every change waits in the task panel.
function AutoApply({ projectId, on }: { projectId: string; on: boolean }) {
  const { pending, error, run } = useRun();
  return (
    <Field orientation="horizontal" data-invalid={error ? true : undefined} className="items-start">
      <Switch
        id="triage-auto"
        checked={on}
        disabled={pending}
        onCheckedChange={(v) => run(() => setTriageAutoApply(projectId, v))}
        aria-describedby="triage-auto-desc"
      />
      <div className="flex min-w-0 flex-1 flex-col gap-1">
        <FieldLabel htmlFor="triage-auto" className="font-normal">
          Apply sure changes without approval
        </FieldLabel>
        <FieldDescription id="triage-auto-desc">
          {on
            ? "On: changes triage is sure of are made right away (you can undo them). Less sure ones wait for approval."
            : "Off: triage only suggests. Every change waits for you to accept it in the task panel."}
        </FieldDescription>
        <FieldError>{error}</FieldError>
      </div>
    </Field>
  );
}
