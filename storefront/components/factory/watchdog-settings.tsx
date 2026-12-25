"use client";

import { BellRingIcon } from "lucide-react";
import { useState, useTransition } from "react";

import { setWatchdog } from "@/app/factory/projects/[id]/board/actions";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";

import { FLAG_KINDS, type FlagKind, type Watchdog } from "./flags";

type Threshold = Exclude<keyof Watchdog, "disabled">;

// lease_stale has no threshold: a lease has its own end.
const ROWS: Record<FlagKind, { text: string; field?: Threshold; unit?: string; max?: number }> = {
  lease_stale: { text: "The agent's lease ran out and nothing handed the ticket back" },
  no_pr: { text: "Claimed for coding with no pull request", field: "no_pr_hours", unit: "hours", max: 720 },
  feedback_loop: { text: "Sent back by checks or review", field: "feedback_rounds", unit: "times", max: 3 },
  waiting_review: { text: "Waiting for review", field: "waiting_review_days", unit: "days", max: 90 },
  waiting_qa: { text: "Merged, waiting to be released", field: "waiting_qa_days", unit: "days", max: 90 },
};

// Owner setting (agent-queue.md ADR-Q10): when a ticket counts as stuck.
export function WatchdogSettings({ projectId, watchdog }: { projectId: string; watchdog: Watchdog }) {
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
          const res = await setWatchdog(projectId, {
            no_pr_hours: Number(f.get("no_pr_hours")),
            feedback_rounds: Number(f.get("feedback_rounds")),
            waiting_review_days: Number(f.get("waiting_review_days")),
            waiting_qa_days: Number(f.get("waiting_qa_days")),
            disabled: FLAG_KINDS.filter((k) => !f.has(`on_${k}`)),
          });
          if (res.error) setError(res.error);
          else setSaved(true);
        });
      }}
    >
      <Field data-invalid={error ? true : undefined}>
        <FieldLabel>Stuck tickets</FieldLabel>
        <FieldDescription>
          Flag tickets that sit still, on the board and in the Work view, and notify the people on them once. Nothing is
          moved. Checked every 5 minutes.
        </FieldDescription>
        <ul className="flex flex-col gap-3">
          {FLAG_KINDS.map((k) => {
            const { text, field, unit, max } = ROWS[k];
            return (
              <li key={k} className="flex flex-wrap items-center gap-x-3 gap-y-2">
                <Checkbox id={`watchdog-${k}`} name={`on_${k}`} defaultChecked={!watchdog.disabled.includes(k)} />
                <FieldLabel htmlFor={`watchdog-${k}`} className="font-normal">
                  {text}
                </FieldLabel>
                {field && (
                  <span className="flex items-center gap-2 text-sm text-muted-foreground">
                    <Input
                      name={field}
                      type="number"
                      min={1}
                      max={max}
                      required
                      defaultValue={watchdog[field]}
                      aria-label={`${text}: ${unit}`}
                      className="w-20"
                    />
                    {unit}
                  </span>
                )}
              </li>
            );
          })}
        </ul>
        <FieldError>{error}</FieldError>
        <div className="flex items-center gap-3">
          <Button type="submit" variant="outline" disabled={pending}>
            <BellRingIcon data-icon="inline-start" />
            Save stuck-ticket flags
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
