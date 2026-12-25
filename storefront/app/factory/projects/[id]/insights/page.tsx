import { notFound, redirect } from "next/navigation";
import type { ReactNode } from "react";

import { duration } from "@/components/factory/activity/model";
import { type Metrics, percent, period, REASONS, sinceDate, STAGES, weekLabel } from "@/components/factory/insights/model";
import { PeriodSelect } from "@/components/factory/insights/period-select";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { factory } from "@/lib/auth";

export const metadata = { title: "Insights | Oido Software Factory" };

const NUM = "text-right tabular-nums";
const time = (secs: number | null) => (secs == null ? "—" : duration(secs));

export default async function InsightsPage({ params, searchParams }: PageProps<"/factory/projects/[id]/insights">) {
  const [{ id }, sp] = await Promise.all([params, searchParams]);
  const days = period(sp.days);
  const res = await factory<Metrics>(`/projects/${encodeURIComponent(id)}/metrics?since=${sinceDate(days)}`);
  if (res.status === 401) redirect("/");
  if (res.status === 404) notFound();
  const m = res.status === 200 ? res.data! : null;

  return (
    <div className="mx-auto flex w-full max-w-5xl flex-col gap-6">
      <div className="flex flex-wrap items-end justify-between gap-4">
        <div className="flex flex-col gap-1">
          <h1 className="min-w-0 break-words text-3xl font-semibold tracking-tight">Insights</h1>
          <p className="text-muted-foreground">How long each stage takes, and how reliably agents finish their tickets.</p>
        </div>
        <PeriodSelect days={days} />
      </div>
      {!m ? (
        <p className="text-destructive">Couldn&apos;t load the insights. Try again in a moment.</p>
      ) : (
        <>
          <Section title="Time per stage" description="Half of the tickets were faster than the median; 9 in 10 were faster than the 90th percentile.">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Stage</TableHead>
                  <TableHead className="text-right">Median</TableHead>
                  <TableHead className="text-right">90th percentile</TableHead>
                  <TableHead className="text-right">Measured</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {m.stages.map((s) => (
                  <TableRow key={s.stage}>
                    <TableCell className="whitespace-normal">
                      {STAGES[s.stage]?.label ?? s.stage}
                      <span className="block text-xs text-muted-foreground">{STAGES[s.stage]?.hint}</span>
                    </TableCell>
                    <TableCell className={NUM}>{time(s.p50_secs)}</TableCell>
                    <TableCell className={NUM}>{time(s.p90_secs)}</TableCell>
                    <TableCell className={NUM}>{s.count}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </Section>

          <Section title="Agent tokens" description="Failure rate: runs released as failed or that stopped responding. Attempts, run time and cost are reported by osf run.">
            {m.tokens.length ? (
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Token</TableHead>
                    <TableHead className="text-right">Runs</TableHead>
                    <TableHead className="text-right">Failure rate</TableHead>
                    <TableHead className="text-right">Feedback rounds</TableHead>
                    <TableHead className="text-right">Attempts per run</TableHead>
                    <TableHead className="text-right">Median run</TableHead>
                    <TableHead className="text-right">Known cost</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {m.tokens.map((t) => (
                    <TableRow key={t.token_id}>
                      <TableCell>{t.name}</TableCell>
                      <TableCell className={NUM}>{t.runs}</TableCell>
                      <TableCell className={NUM}>{t.runs ? `${percent(t.failure_rate)} (${t.failed + t.expired})` : "—"}</TableCell>
                      <TableCell className={NUM}>{t.feedback_rounds}</TableCell>
                      <TableCell className={NUM}>{t.avg_attempts == null ? "—" : t.avg_attempts.toFixed(1)}</TableCell>
                      <TableCell className={NUM}>{time(t.run_p50_secs)}</TableCell>
                      <TableCell className={NUM}>{t.cost_usd == null ? "—" : `$${t.cost_usd.toFixed(2)}`}</TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            ) : (
              <p className="text-sm text-muted-foreground">No agent finished a run in this period.</p>
            )}
          </Section>

          <div className="grid items-start gap-6 md:grid-cols-2">
            <Section title="Tickets done per week" description={`${m.throughput.total} in this period. Weeks start on Monday (UTC); the first and last may be partial.`}>
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Week of</TableHead>
                    <TableHead className="text-right">Done</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {m.throughput.per_week.toReversed().map((w) => (
                    <TableRow key={w.week}>
                      <TableCell>{weekLabel(w.week)}</TableCell>
                      <TableCell className={NUM}>{w.done}</TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </Section>

            <Section title="Why agents gave tickets back" description="Releases by reason, most frequent first.">
              {m.release_reasons.length ? (
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>Reason</TableHead>
                      <TableHead className="text-right">Releases</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {m.release_reasons.map((r) => (
                      <TableRow key={r.reason}>
                        <TableCell>{REASONS[r.reason] ?? (r.reason || "Unknown")}</TableCell>
                        <TableCell className={NUM}>{r.count}</TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              ) : (
                <p className="text-sm text-muted-foreground">No ticket was given back in this period.</p>
              )}
            </Section>
          </div>
        </>
      )}
    </div>
  );
}

function Section({ title, description, children }: { title: string; description: string; children: ReactNode }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{title}</h2>
        </CardTitle>
        <CardDescription>{description}</CardDescription>
      </CardHeader>
      <CardContent>{children}</CardContent>
    </Card>
  );
}
