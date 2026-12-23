// Shared by the projects overview's server page and its client rows: a
// "use client" module's values reach a server component only as client
// references, so these live in a plain module.

// GET /projects/stats, one row per project the user is a member of.
export type ProjectStats = {
  id: string;
  name: string;
  key: string;
  updated_at: string;
  open_tasks: number;
  active_tasks: number;
  todo_tasks: number;
  done_tasks: number;
  blocked_tasks: number;
  not_actionable: number;
  awaiting_approval: number;
  overdue_tasks: number;
  agents_working: number;
  repos: number;
  last_activity_at: string;
};

// What waits on a person, in the order a person should look at it.
export const ATTENTION = [
  { field: "awaiting_approval", label: (n: number) => `${n} awaiting approval` },
  { field: "not_actionable", label: (n: number) => `${n} needs info` },
  { field: "blocked_tasks", label: (n: number) => `${n} blocked` },
  { field: "overdue_tasks", label: (n: number) => `${n} overdue` },
] as const;

// The kinds with something waiting, each with its total and the projects
// behind it (most first). Nothing waiting → [].
export function attentionKinds(projects: ProjectStats[]) {
  return ATTENTION.map((a) => {
    const from = projects.filter((p) => p[a.field] > 0).sort((x, y) => y[a.field] - x[a.field]);
    return { ...a, from, total: from.reduce((n, p) => n + p[a.field], 0) };
  }).filter((k) => k.total > 0);
}
