// Insights page: GET /projects/{id}/metrics (factory api/metrics.go) and its
// wording. Pure, so model.test.ts can run it.

export type StageMetric = { stage: string; count: number; p50_secs: number | null; p90_secs: number | null };
export type TokenMetric = {
  token_id: string;
  name: string;
  runs: number;
  completed: number;
  failed: number;
  expired: number;
  failure_rate: number;
  feedback_rounds: number;
  // from osf run's own report; null when no run sent one
  reported_runs: number;
  avg_attempts: number | null;
  run_p50_secs: number | null;
  cost_usd: number | null;
};
export type Metrics = {
  since: string;
  stages: StageMetric[];
  throughput: { total: number; per_week: { week: string; done: number }[] };
  tokens: TokenMetric[];
  release_reasons: { reason: string; count: number }[];
};

export const STAGES: Record<string, { label: string; hint: string }> = {
  refine: { label: "Refining", hint: "claimed for refining → refined" },
  ready: { label: "Ready, waiting", hint: "refined → first claimed for coding" },
  code: { label: "Coding", hint: "claimed for coding → handed back, each pass" },
  review: { label: "Review", hint: "handed back → pull request merged" },
  release: { label: "Release", hint: "merged → in production or a done column" },
};

export const REASONS: Record<string, string> = { needs_info: "Needs info", blocked: "Blocked", failed: "Failed" };

// Periods to pick from, in days; ?days= in the page's URL.
export const PERIODS = [7, 28, 90, 365];
export const DEFAULT_PERIOD = 28;
export const period = (v: unknown) => PERIODS.find((d) => String(d) === v) ?? DEFAULT_PERIOD;

// The API's ?since= for the last `days` days: a UTC date.
export const sinceDate = (days: number, now = Date.now()) => new Date(now - days * 86_400_000).toISOString().slice(0, 10);

export const percent = (r: number) => `${Math.round(r * 100)}%`;

// A UTC date ("2026-12-21") as "Dec 21, 2026", the same on server and client.
export const weekLabel = (d: string) =>
  new Date(`${d}T00:00:00Z`).toLocaleDateString("en", { month: "short", day: "numeric", year: "numeric", timeZone: "UTC" });
