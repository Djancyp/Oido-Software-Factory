export type Notification = {
  id: number;
  project_id: string | null;
  task_id: string | null;
  kind: string;
  payload: unknown;
  read_at: string | null;
  created_at: string | null;
};

export const PAGE_SIZE = 20;

const LABELS: Record<string, string> = {
  "member.add": "Added to a project",
  "task.assign": "Task assigned to you",
  "task.approve": "Task approved",
  "agent.release": "Agent released a task",
  "pr.feedback": "Pull request feedback",
};

export function kindLabel(kind: string): string {
  return LABELS[kind] ?? "Notification";
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

/**
 * Link target derived only from validated project_id. The board addresses tasks
 * by key (?task=KEY), which the API does not expose, so task_id alone cannot
 * produce a task anchor; tasks link to the project board.
 */
export function notificationHref(n: Pick<Notification, "kind" | "project_id" | "task_id">): string | null {
  if (!n.project_id || !UUID.test(n.project_id)) return null;
  const base = `/factory/projects/${n.project_id}`;
  return n.task_id && UUID.test(n.task_id) ? `${base}/board` : base;
}

/** Short plain-text summary from untrusted payload (string fields only). */
export function payloadText(payload: unknown): string {
  if (!payload || typeof payload !== "object") return "";
  const p = payload as Record<string, unknown>;
  for (const k of ["title", "message", "summary", "text"]) {
    if (typeof p[k] === "string" && p[k]) return (p[k] as string).slice(0, 200);
  }
  return "";
}

export function formatCount(n: number): string {
  return n > 99 ? "99+" : String(n);
}

/** Untrusted list response → array; null or non-array payload becomes []. */
export function asPage(data: unknown): Notification[] {
  return Array.isArray(data) ? (data as Notification[]) : [];
}

/** Append a page, dropping duplicates by id, newest first. */
export function mergePage(existing: Notification[], page: Notification[]): Notification[] {
  const seen = new Set(existing.map((n) => n.id));
  return [...existing, ...page.filter((n) => !seen.has(n.id))];
}

export function nextCursor(items: Notification[]): number | null {
  return items.length ? items[items.length - 1].id : null;
}

export function hasMore(page: Notification[], limit = PAGE_SIZE): boolean {
  return page.length >= limit;
}
