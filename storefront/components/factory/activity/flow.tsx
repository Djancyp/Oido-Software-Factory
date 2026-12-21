"use client";

import { useState } from "react";

import { duration, type Flow as FlowData, type Stage, usageTotal } from "@/components/factory/activity/model";
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from "@/components/ui/tooltip";

const dayLabel = (d: string) => new Date(`${d}T00:00:00Z`).toLocaleDateString(undefined, { month: "short", day: "numeric", timeZone: "UTC" });

function Figure({ label, value, hint }: { label: string; value: string | number; hint?: string }) {
  return (
    <div className="flex flex-col gap-0.5">
      <span className="text-xs text-muted-foreground">{label}</span>
      <span className="text-xl font-semibold tabular-nums">{value}</span>
      {hint && <span className="text-xs text-muted-foreground">{hint}</span>}
    </div>
  );
}

// Tasks done per day: one series, so no legend; bars grow from the baseline
// with a 2px gap, a tooltip per bar (hit target = the full column), and the
// same numbers as a table for screen readers and anyone who prefers it.
function Throughput({ perDay }: { perDay: FlowData["throughput"]["per_day"] }) {
  const max = Math.max(1, ...perDay.map((d) => d.done));
  return (
    <div className="flex flex-col gap-2">
      <TooltipProvider>
        <div className="flex h-24 items-end gap-0.5 border-b border-border" aria-hidden>
          {perDay.map((d) => (
            <Tooltip key={d.day}>
              <TooltipTrigger render={<div className="flex h-full flex-1 items-end" />}>
                <div
                  className="w-full rounded-t bg-primary"
                  style={{ height: d.done ? `${(d.done / max) * 100}%` : 0, minHeight: d.done ? 2 : 0 }}
                />
              </TooltipTrigger>
              <TooltipContent>
                {dayLabel(d.day)}: {d.done} done
              </TooltipContent>
            </Tooltip>
          ))}
        </div>
      </TooltipProvider>
      <div className="flex justify-between text-xs text-muted-foreground" aria-hidden>
        <span>{dayLabel(perDay[0].day)}</span>
        <span>{dayLabel(perDay[perDay.length - 1].day)}</span>
      </div>
      <details className="text-xs text-muted-foreground">
        <summary className="cursor-pointer">Show as table</summary>
        <table className="mt-1">
          <thead>
            <tr>
              <th className="pr-4 text-left font-medium">Day (UTC)</th>
              <th className="text-right font-medium">Tasks done</th>
            </tr>
          </thead>
          <tbody>
            {perDay.map((d) => (
              <tr key={d.day}>
                <td className="pr-4">{dayLabel(d.day)}</td>
                <td className="text-right tabular-nums">{d.done}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </details>
    </div>
  );
}

// Flow: how work moves through the pipeline, over 7 or 30 days.
export function Flow({ projectId, initial }: { projectId: string; initial: FlowData }) {
  const [f, setF] = useState(initial);
  const [error, setError] = useState(false);
  const pick = async (days: string) => {
    try {
      const res = await fetch(`/api/factory/projects/${encodeURIComponent(projectId)}/flow?days=${days}`, { cache: "no-store" });
      if (!res.ok) throw new Error(String(res.status));
      setF(await res.json());
      setError(false);
    } catch {
      setError(true);
    }
  };
  const stage = (s: Pick<Stage, "median_secs">) => (s.median_secs == null ? "—" : duration(s.median_secs));
  return (
    <Card>
      <CardHeader>
        <CardTitle>Flow</CardTitle>
        <CardDescription>How work moved through the pipeline. Times are medians.</CardDescription>
        <CardAction>
          <NativeSelect size="sm" aria-label="Period" value={String(f.days)} onChange={(e) => pick(e.target.value)}>
            <NativeSelectOption value="7">Last 7 days</NativeSelectOption>
            <NativeSelectOption value="30">Last 30 days</NativeSelectOption>
          </NativeSelect>
        </CardAction>
      </CardHeader>
      <CardContent className="grid gap-6 md:grid-cols-[2fr_3fr]">
        {error && <p className="text-sm text-destructive md:col-span-2">Couldn&apos;t load that period; try again.</p>}
        <div className="flex flex-col gap-2">
          <Figure label="Tasks done" value={f.throughput.total} />
          <Throughput perDay={f.throughput.per_day} />
        </div>
        <div className="grid grid-cols-2 content-start gap-4 sm:grid-cols-3">
          <Figure label="Refining" value={stage(f.refine)} hint={`${f.refine.count} refined`} />
          <Figure label="Coding" value={stage(f.code)} hint={`${f.code.count} handed back done`} />
          <Figure label="Waiting for merge" value={stage(f.review)} hint={`${f.review.count} merged`} />
          <Figure
            label="Sent back by CI / review"
            value={f.feedback.tasks}
            hint={`task${f.feedback.tasks === 1 ? "" : "s"}, ${f.feedback.rounds} round${f.feedback.rounds === 1 ? "" : "s"}`}
          />
          <Figure
            label="Given back unfinished"
            value={f.refine.handed_back + f.code.handed_back}
            hint="released or stopped responding"
          />
          <Figure
            label="Refinement missed files"
            value={f.predictions.checked ? `${f.predictions.missed} of ${f.predictions.checked}` : "—"}
            hint="changed files outside the predicted paths"
          />
        </div>
        <div className="flex flex-col gap-2 md:col-span-2">
          <span className="text-xs text-muted-foreground">Agent usage (osf run, as reported by the agent)</span>
          {f.usage.per_day.length ? (
            <table className="w-fit text-sm">
              <tbody className="tabular-nums">
                {f.usage.per_day.map((d) => (
                  <tr key={d.day}>
                    <td className="pr-4 text-muted-foreground">{dayLabel(d.day)}</td>
                    <td>{usageTotal(d)}</td>
                  </tr>
                ))}
                <tr className="font-medium">
                  <td className="pr-4">Total</td>
                  <td>{usageTotal(f.usage.total)}</td>
                </tr>
              </tbody>
            </table>
          ) : (
            <span className="text-sm text-muted-foreground">No agent runs reported usage in this period.</span>
          )}
        </div>
      </CardContent>
    </Card>
  );
}
