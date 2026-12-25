"use client";

import { useState, useTransition } from "react";

import { setAutoApprove } from "@/app/factory/projects/[id]/board/actions";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Switch } from "@/components/ui/switch";

// Owner setting (OSF-120, pipeline.md ADR-P05): off by default. A refinement held only for its high
// blast radius is approved without a click when Jev is sure it is harmless; protected paths never are.
export function AutoApprove({ projectId, enabled }: { projectId: string; enabled: boolean }) {
  const [pending, start] = useTransition();
  const [on, setOn] = useState(enabled);
  const [error, setError] = useState<string | null>(null);
  return (
    <Field data-invalid={error ? true : undefined}>
      <div className="flex items-center gap-3">
        <Switch
          id="auto-approve"
          checked={on}
          disabled={pending}
          aria-describedby="auto-approve-desc"
          onCheckedChange={(next) =>
            start(async () => {
              setError(null);
              const res = await setAutoApprove(projectId, next);
              if (res.error) setError(res.error);
              else setOn(next);
            })
          }
        />
        <FieldLabel htmlFor="auto-approve">Auto-approve high blast radius</FieldLabel>
      </div>
      <FieldDescription id="auto-approve-desc">
        A refined task held only because its blast radius is high is approved without a click when TypeSafe is sure
        it doesn&apos;t touch auth, secrets, billing, data migrations or CI, and that the spec matches the ticket.
        Unsure or failed checks, and anything touching the protected paths, still wait for a member.
      </FieldDescription>
      <FieldError>{error}</FieldError>
    </Field>
  );
}
