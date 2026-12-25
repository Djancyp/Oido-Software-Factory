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
  "task.flag": "Ticket needs attention",
};

export function kindLabel(kind: string): string {
  return LABELS[kind] ?? "Notification";
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const TASK_KEY = /^[A-Z][A-Z0-9]{1,9}-\d+$/;

function str(payload: unknown, key: string): string {
  if (!payload || typeof payload !== "object") return "";
  const v = (payload as Record<string, unknown>)[key];
  return typeof v === "string" ? v : "";
}

/** Validated task key (PROJECT-NUMBER) from an untrusted payload, or "". */
export function taskKey(payload: unknown): string {
  const key = str(payload, "key");
  return TASK_KEY.test(key) ? key : "";
}

/**
 * Link target derived only from validated project_id and task key. Task
 * notifications open the task sheet on the board (?task=KEY); without a valid
 * key they fall back to the board, and project notifications to the project.
 */
export function notificationHref(n: Pick<Notification, "kind" | "project_id" | "task_id" | "payload">): string | null {
  if (!n.project_id || !UUID.test(n.project_id)) return null;
  const base = `/factory/projects/${n.project_id}`;
  if (!n.task_id || !UUID.test(n.task_id)) return base;
  const key = taskKey(n.payload);
  return key ? `${base}/board?task=${key}` : `${base}/board`;
}

/**
 * Short plain-text summary from untrusted payload (string fields only): what
 * the notification is about (task key and title, or project name), followed by
 * any message the sender attached.
 */
export function payloadText(payload: unknown): string {
  const key = taskKey(payload);
  const title = str(payload, "title");
  const subject = key ? (title ? `${key} · ${title}` : key) : title || str(payload, "project");
  let extra = "";
  for (const k of ["message", "summary", "note", "reason", "text"]) {
    extra = str(payload, k);
    if (extra) break;
  }
  return [subject, extra].filter(Boolean).join(" — ").slice(0, 200);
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
