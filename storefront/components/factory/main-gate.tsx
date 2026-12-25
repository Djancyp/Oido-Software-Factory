"use client";

import { useState, useTransition } from "react";

import { setMainGate } from "@/app/factory/projects/[id]/board/actions";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Switch } from "@/components/ui/switch";

// Owner setting (OSF-134, pipeline.md ADR-P10): on by default.
export function MainGate({ projectId, enabled }: { projectId: string; enabled: boolean }) {
  const [pending, start] = useTransition();
  const [on, setOn] = useState(enabled);
  const [error, setError] = useState<string | null>(null);
  return (
    <Field data-invalid={error ? true : undefined}>
      <div className="flex items-center gap-3">
        <Switch
          id="main-gate"
          checked={on}
          disabled={pending}
          aria-describedby="main-gate-desc"
          onCheckedChange={(next) =>
            start(async () => {
              setError(null);
              const res = await setMainGate(projectId, next);
              if (res.error) setError(res.error);
              else setOn(next);
            })
          }
        />
        <FieldLabel htmlFor="main-gate">Pause coding while main is red</FieldLabel>
      </div>
      <FieldDescription id="main-gate-desc">
        While CI fails on the branch agents start from, coding agents get no new tasks for that repository, so they
        don&apos;t stack pull requests on a broken base. Tasks tagged <code className="font-mono">fixes-main</code> are
        still handed out, first. Refining goes on.
      </FieldDescription>
      <FieldError>{error}</FieldError>
    </Field>
  );
}
