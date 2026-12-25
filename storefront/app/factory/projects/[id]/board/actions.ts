"use server";

import { refresh } from "next/cache";
import { redirect, unstable_rethrow } from "next/navigation";

import type { TaskPage } from "@/components/factory/board/model";
import type { Watchdog } from "@/components/factory/flags";
import { factory } from "@/lib/auth";

// Board mutations, called from the client inside transitions (useOptimistic).
// factory() re-verifies the session and the service scopes every id to the
// user's own project, so ids from the client can't reach other projects.
// Always refresh(): on failure the optimistic state falls back to server truth.

type Id = string | number;
export type Result = { error: string | null };

const seg = (v: unknown) => encodeURIComponent(String(v ?? ""));

const MESSAGES: Record<number, string> = {
  409: "That conflicts with the board's current state. It has been reloaded.",
  404: "That item no longer exists. The board has been reloaded.",
};

const WIP_LIMIT = "wip_limit: ";

async function call(path: string, method: string, body?: unknown): Promise<Result> {
  let res;
  try {
    res = await factory(path, { method, body });
  } catch (e) {
    unstable_rethrow(e); // factory() may redirect to login
    refresh();
    return { error: "The server had a problem. Try again." };
  }
  if (res.status === 401) redirect("/");
  refresh();
  if (res.status >= 400) {
    const detail = typeof res.data === "string" && res.data ? res.data.trim() : "";
    // a full column (board.md "WIP limits"): the factory's text says which one
    if (res.status === 409 && detail.startsWith(WIP_LIMIT)) return { error: cap(detail.slice(WIP_LIMIT.length)) };
    return { error: res.status === 400 && detail ? cap(detail) : MESSAGES[res.status] ?? (cap(detail) || "Couldn't save.") };
  }
  return { error: null };
}

const cap = (s: string) => (s ? s[0].toUpperCase() + s.slice(1) + "." : s);
const p = (projectId: Id) => `/projects/${seg(projectId)}`;

// ---- paging (board.md ADR-B08). A read: no call(), no refresh().

export async function loadTaskPage(
  projectId: Id,
  statusId: Id,
  cursor: string | null,
  opts: { limit?: number; archived?: boolean } = {},
): Promise<TaskPage | { error: string }> {
  const q = [`status_id=${seg(statusId)}`];
  if (cursor) q.push(`cursor=${seg(cursor)}`);
  if (opts.limit != null) q.push(`limit=${seg(Math.trunc(Number(opts.limit)))}`);
  if (opts.archived) q.push(`archived=${seg(1)}`);
  let res;
  try {
    res = await factory<TaskPage | string>(`${p(projectId)}/tasks?${q.join("&")}`);
  } catch (e) {
    unstable_rethrow(e); // factory() may redirect to login
    return { error: "The server had a problem. Try again." };
  }
  if (res.status === 401) redirect("/");
  const data = res.data;
  if (res.status !== 200 || !data || typeof data === "string") {
    return { error: typeof data === "string" && data ? cap(data) : "Couldn't load more tasks." };
  }
  return { tasks: data.tasks ?? [], next_cursor: data.next_cursor ?? null, has_more: Boolean(data.has_more) };
}

export async function createTask(projectId: Id, statusId: Id, title: string, parentId?: Id | null) {
  const body: Record<string, unknown> = { status_id: String(statusId), title: String(title) };
  if (parentId) body.parent_id = String(parentId);
  return call(`${p(projectId)}/tasks`, "POST", body);
}

export async function moveTask(projectId: Id, taskId: Id, statusId: Id, afterId: Id | null) {
  return call(`${p(projectId)}/tasks/${seg(taskId)}/move`, "POST", {
    status_id: String(statusId),
    after_id: afterId ? String(afterId) : null,
  });
}

export async function archiveTask(projectId: Id, taskId: Id) {
  return call(`${p(projectId)}/tasks/${seg(taskId)}`, "PATCH", { archived: true });
}

// ---- bulk actions: one request for the whole selection, all or nothing.

async function bulk(projectId: Id, action: "move" | "priority" | "tag" | "archive" | "delete", taskIds: Id[], field: Record<string, string> = {}) {
  return call(`${p(projectId)}/tasks/bulk`, "POST", { action, task_ids: taskIds.map(String), ...field });
}

export async function bulkMoveTasks(projectId: Id, taskIds: Id[], statusId: Id) {
  return bulk(projectId, "move", taskIds, { status_id: String(statusId) });
}

export async function bulkSetPriority(projectId: Id, taskIds: Id[], priority: string) {
  return bulk(projectId, "priority", taskIds, { priority: String(priority) });
}

export async function bulkTagTasks(projectId: Id, taskIds: Id[], tagId: Id) {
  return bulk(projectId, "tag", taskIds, { tag_id: String(tagId) });
}

export async function bulkArchiveTasks(projectId: Id, taskIds: Id[]) {
  return bulk(projectId, "archive", taskIds);
}

// Archived tasks only (the API answers 400 otherwise); linked issues stay open on GitHub.
export async function bulkDeleteTasks(projectId: Id, taskIds: Id[]) {
  return bulk(projectId, "delete", taskIds);
}

export async function createStatus(projectId: Id, name: string) {
  return call(`${p(projectId)}/statuses`, "POST", { name: String(name) });
}

export async function renameStatus(projectId: Id, statusId: Id, name: string) {
  return call(`${p(projectId)}/statuses/${seg(statusId)}`, "PATCH", { name: String(name) });
}

export async function moveStatus(projectId: Id, statusId: Id, afterId: Id | null) {
  return call(`${p(projectId)}/statuses/${seg(statusId)}/move`, "POST", { after_id: afterId ? String(afterId) : null });
}

export async function deleteStatus(projectId: Id, statusId: Id) {
  return call(`${p(projectId)}/statuses/${seg(statusId)}`, "DELETE");
}

// patch: any of title, description, priority, start_at, due_at,
// estimate_min, archived, actionable, parent_id; null clears. The service validates every field.
const TASK_FIELDS = ["title", "description", "priority", "start_at", "due_at", "estimate_min", "archived", "actionable", "parent_id"];

export async function updateTask(projectId: Id, taskId: Id, patch: Record<string, unknown> | null | undefined) {
  const body = Object.fromEntries(Object.entries(patch ?? {}).filter(([k]) => TASK_FIELDS.includes(k)));
  return call(`${p(projectId)}/tasks/${seg(taskId)}`, "PATCH", body);
}

export async function deleteTask(projectId: Id, taskId: Id) {
  return call(`${p(projectId)}/tasks/${seg(taskId)}`, "DELETE");
}

export async function setTaskTag(projectId: Id, taskId: Id, tagId: Id, on: boolean) {
  return call(`${p(projectId)}/tasks/${seg(taskId)}/tags/${seg(tagId)}`, on ? "PUT" : "DELETE");
}

// Assigning also makes them a watcher (server side). Assignment isn't a claim.
export async function setTaskAssignee(projectId: Id, taskId: Id, userId: Id, on: boolean) {
  return call(`${p(projectId)}/tasks/${seg(taskId)}/assignees/${seg(userId)}`, on ? "PUT" : "DELETE");
}

export async function setTaskWatcher(projectId: Id, taskId: Id, userId: Id, on: boolean) {
  return call(`${p(projectId)}/tasks/${seg(taskId)}/watchers/${seg(userId)}`, on ? "PUT" : "DELETE");
}

// ---- checklist items (board.md phase 2)

const checklist = (projectId: Id, taskId: Id) => `${p(projectId)}/tasks/${seg(taskId)}/checklist`;

export async function addChecklistItem(projectId: Id, taskId: Id, text: string) {
  return call(checklist(projectId, taskId), "POST", { text: String(text) });
}

export async function updateChecklistItem(projectId: Id, taskId: Id, itemId: Id, patch: { text?: string; done?: boolean }) {
  const body = Object.fromEntries(Object.entries(patch ?? {}).filter(([k]) => ["text", "done"].includes(k)));
  return call(`${checklist(projectId, taskId)}/${seg(itemId)}`, "PATCH", body);
}

// afterId: the item it lands after; null = first.
export async function moveChecklistItem(projectId: Id, taskId: Id, itemId: Id, afterId: Id | null) {
  return call(`${checklist(projectId, taskId)}/${seg(itemId)}/move`, "POST", { after_id: afterId ? String(afterId) : null });
}

export async function deleteChecklistItem(projectId: Id, taskId: Id, itemId: Id) {
  return call(`${checklist(projectId, taskId)}/${seg(itemId)}`, "DELETE");
}

// Creates a tag and attaches it to the task in one go.
export async function createTagOnTask(projectId: Id, taskId: Id, name: string, color: string) {
  let res;
  try {
    res = await factory<{ id: string } | string>(`${p(projectId)}/tags`, { method: "POST", body: { name: String(name), color: String(color) } });
  } catch (e) {
    unstable_rethrow(e); // factory() may redirect to login
    return { error: "The server had a problem. Try again." };
  }
  if (res.status === 401) redirect("/");
  if (res.status === 409) {
    refresh();
    return { error: "A tag with that name already exists." };
  }
  if (res.status !== 201) {
    refresh();
    return { error: typeof res.data === "string" && res.data ? cap(res.data) : "Couldn't create the tag." };
  }
  return setTaskTag(projectId, taskId, (res.data as { id: string }).id, true);
}

export async function deleteTag(projectId: Id, tagId: Id) {
  return call(`${p(projectId)}/tags/${seg(tagId)}`, "DELETE");
}

// patch: any of name, color, category, wip_limit (null clears the limit), wip_enforce, …
export async function updateStatus(projectId: Id, statusId: Id, patch: Record<string, unknown> | null | undefined) {
  const body = Object.fromEntries(
    Object.entries(patch ?? {}).filter(([k]) => ["name", "color", "category", "wip_limit", "wip_enforce", "agent_role", "on_merge", "qa", "deploy_env"].includes(k)),
  );
  return call(`${p(projectId)}/statuses/${seg(statusId)}`, "PATCH", body);
}

export async function createIssue(projectId: Id, taskId: Id, repoId: Id) {
  let res;
  try {
    res = await factory(`${p(projectId)}/tasks/${seg(taskId)}/issue`, { method: "POST", body: { repo_id: Number(repoId) } });
  } catch (e) {
    unstable_rethrow(e); // factory() may redirect to login
    return { error: "The server had a problem. Try again." };
  }
  if (res.status === 401) redirect("/");
  refresh();
  if (res.status === 201) return { error: null };
  const detail = typeof res.data === "string" ? res.data : "";
  return { error: detail ? cap(detail) : "Couldn't create the issue." };
}

export async function addComment(projectId: Id, taskId: Id, body: string) {
  return call(`${p(projectId)}/tasks/${seg(taskId)}/comments`, "POST", { body: String(body) });
}

// ---- triage (docs/architecture/triage.md)

// The key goes to the factory once, is checked with TypeSafe and stored
// sealed; it is never sent back to the browser.
export async function setTriageKey(projectId: Id, key: string) {
  return call(`${p(projectId)}/triage-key`, "PUT", { key: String(key ?? "") });
}

export async function deleteTriageKey(projectId: Id) {
  return call(`${p(projectId)}/triage-key`, "DELETE");
}

export async function setTriageAutoApply(projectId: Id, on: boolean) {
  return call(`${p(projectId)}/triage`, "PATCH", { auto_apply: Boolean(on) });
}

export async function setStatusHint(projectId: Id, statusId: Id, hint: string | null | undefined) {
  return call(`${p(projectId)}/statuses/${seg(statusId)}`, "PATCH", { triage_hint: String(hint ?? "") });
}

export async function setTagHint(projectId: Id, tagId: Id, hint: string | null | undefined) {
  return call(`${p(projectId)}/tags/${seg(tagId)}`, "PATCH", { triage_hint: String(hint ?? "") });
}

export async function triageTask(projectId: Id, taskId: Id) {
  return call(`${p(projectId)}/tasks/${seg(taskId)}/triage`, "POST");
}

export async function triageUntriaged(projectId: Id) {
  return queue(`${p(projectId)}/triage`);
}

// Re-queues every open task in the column, triaged before or not.
export async function triageStatus(projectId: Id, statusId: Id) {
  return queue(`${p(projectId)}/statuses/${seg(statusId)}/triage`);
}

async function queue(path: string): Promise<Result & { queued?: number }> {
  let res;
  try {
    res = await factory<{ queued: number } | string>(path, { method: "POST" });
  } catch (e) {
    unstable_rethrow(e); // factory() may redirect to login
    return { error: "The server had a problem. Try again." };
  }
  if (res.status === 401) redirect("/");
  refresh();
  if (res.status === 202) return { error: null, queued: (res.data as { queued: number }).queued };
  return { error: typeof res.data === "string" && res.data ? cap(res.data) : "Couldn't start triage." };
}

export async function answerSuggestion(projectId: Id, runId: Id, index: number, accept: boolean) {
  return call(
    `${p(projectId)}/triage-runs/${seg(runId)}/suggestions/${seg(Number(index))}/${accept ? "accept" : "dismiss"}`,
    "POST",
  );
}

export async function undoTriage(projectId: Id, runId: Id) {
  return call(`${p(projectId)}/triage-runs/${seg(runId)}/undo`, "POST");
}

// taskId is blocked by blockerId (agent-queue.md). 409 = would form a cycle.
export async function setBlocker(projectId: Id, taskId: Id, blockerId: Id, on: boolean) {
  const res = await call(`${p(projectId)}/tasks/${seg(taskId)}/blockers/${seg(blockerId)}`, on ? "PUT" : "DELETE");
  return on && res.error === MESSAGES[409] ? { error: "That task already depends on this one, directly or through others." } : res;
}

// ---- agent tokens (agent-queue.md). The token comes back once, here only.

// tasksWrite: the token may also edit tickets (off unless asked for).
export async function createAgentToken(projectId: Id, name: string, tasksWrite = false) {
  let res;
  try {
    res = await factory<{ token: string } | string>(`${p(projectId)}/agent-tokens`, {
      method: "POST",
      body: { name: String(name), tasks_write: tasksWrite === true },
    });
  } catch (e) {
    unstable_rethrow(e); // factory() may redirect to login
    return { error: "The server had a problem. Try again." };
  }
  if (res.status === 401) redirect("/");
  refresh();
  if (res.status !== 201) return { error: typeof res.data === "string" && res.data ? cap(res.data) : "Couldn't create the token." };
  return { error: null, token: (res.data as { token: string }).token };
}

export async function revokeAgentToken(projectId: Id, tokenId: Id) {
  return call(`${p(projectId)}/agent-tokens/${seg(tokenId)}`, "DELETE");
}

// ---- refinement (pipeline.md step 3)

export async function approveTask(projectId: Id, taskId: Id) {
  return call(`${p(projectId)}/tasks/${seg(taskId)}/approve`, "POST");
}

// ---- manual QA gate (board.md ADR-B12). fileCall: the factory says why it refuses.

// fail needs a note; override (owner only) passes with unticked acceptance criteria.
export async function qaTask(projectId: Id, taskId: Id, b: { result: "pass" | "fail"; note?: string; override?: string }) {
  return fileCall(`${p(projectId)}/tasks/${seg(taskId)}/qa`, "POST", {
    result: String(b.result),
    note: String(b.note ?? ""),
    override: String(b.override ?? ""),
  });
}

export async function releaseTask(projectId: Id, taskId: Id) {
  return fileCall(`${p(projectId)}/tasks/${seg(taskId)}/release`, "POST");
}

export async function tickAcceptance(projectId: Id, taskId: Id, ord: number, done: boolean) {
  return call(`${p(projectId)}/tasks/${seg(taskId)}/acceptance/${seg(Number(ord))}`, "PUT", { done: Boolean(done) });
}

export async function setProtectedPaths(projectId: Id, text: string) {
  const paths = String(text ?? "")
    .split("\n")
    .map((s) => s.trim())
    .filter(Boolean);
  return call(`${p(projectId)}/protected-paths`, "PUT", { paths });
}

// "name: category" per line → {name: category}; the factory validates.
export async function setCheckCategories(projectId: Id, text: string) {
  const categories: Record<string, string> = {};
  for (const line of String(text ?? "").split("\n")) {
    if (!line.trim()) continue;
    const i = line.lastIndexOf(":");
    if (i < 0) return { error: `“${line.trim()}”: write it as name: static, dynamic or other` };
    categories[line.slice(0, i).trim()] = line.slice(i + 1).trim().toLowerCase();
  }
  return call(`${p(projectId)}/check-categories`, "PUT", { categories });
}

// Auto-approve of high-blast refinements (OSF-120); owner only, the factory validates.
export async function setAutoApprove(projectId: Id, enabled: boolean) {
  return call(`${p(projectId)}/auto-approve`, "PUT", { enabled: !!enabled });
}

// Main-green gate (OSF-134); owner only, the factory validates.
export async function setMainGate(projectId: Id, enabled: boolean) {
  return call(`${p(projectId)}/main-gate`, "PUT", { enabled: !!enabled });
}

// Auto-merge criteria (OSF-30); the factory validates.
export async function setAutoMerge(
  projectId: Id,
  b: { enabled: boolean; max_blast_radius: string; require_approval: boolean; method: string },
) {
  return call(`${p(projectId)}/auto-merge`, "PUT", {
    enabled: !!b.enabled,
    max_blast_radius: String(b.max_blast_radius),
    require_approval: !!b.require_approval,
    method: String(b.method),
  });
}

// What closes a task's GitHub issue (board.md ADR-B09): merge | deploy | manual; owner only, the factory validates.
export async function setCloseOn(projectId: Id, closeOn: string) {
  return call(p(projectId), "PATCH", { close_on: String(closeOn) });
}

// Maps deploy environments to columns (board.md ADR-B10): env per status id,
// "" unmaps. Only changed columns are sent; the first error stops.
export async function setDeployEnvs(projectId: Id, envs: Record<string, string>) {
  for (const [statusId, env] of Object.entries(envs ?? {})) {
    const res = await call(`${p(projectId)}/statuses/${seg(statusId)}`, "PATCH", { deploy_env: String(env ?? "").trim() });
    if (res.error) return res;
  }
  return { error: null };
}

// Follow-up filing caps per 24 h (agent-queue.md ADR-Q06); the factory validates.
export async function setFilingCaps(projectId: Id, b: { per_token: number; per_project: number }) {
  return call(`${p(projectId)}/filing-caps`, "PUT", {
    per_token: Number(b.per_token),
    per_project: Number(b.per_project),
  });
}

// When a ticket counts as stuck (agent-queue.md ADR-Q10); owner only, the factory validates.
export async function setWatchdog(projectId: Id, b: Watchdog) {
  return call(`${p(projectId)}/watchdog`, "PUT", {
    no_pr_hours: Number(b.no_pr_hours),
    feedback_rounds: Number(b.feedback_rounds),
    waiting_review_days: Number(b.waiting_review_days),
    waiting_qa_days: Number(b.waiting_qa_days),
    disabled: (b.disabled ?? []).map(String),
  });
}

// ---- members (pipeline.md). Owner adds by GitHub login; anyone can leave.

export async function addMember(projectId: Id, login: string) {
  let res;
  try {
    res = await factory(`${p(projectId)}/members`, { method: "POST", body: { login: String(login) } });
  } catch (e) {
    unstable_rethrow(e); // factory() may redirect to login
    return { error: "The server had a problem. Try again." };
  }
  if (res.status === 401) redirect("/");
  refresh();
  if (res.status === 422) return { error: "Nobody with that GitHub login has signed in here yet. Ask them to sign in once." };
  if (res.status !== 201) return { error: typeof res.data === "string" && res.data ? cap(res.data) : "Couldn't add them." };
  return { error: null };
}

export async function removeMember(projectId: Id, userId: Id) {
  return call(`${p(projectId)}/members/${seg(userId)}`, "DELETE");
}

// ---- project files (files.md). Uploads go from the browser straight to the
// factory (PUT /api/factory/projects/{id}/files), past Next's body limit.

// The factory's messages here ("folder is not empty") are written for people.
async function fileCall(path: string, method: string, body?: unknown): Promise<Result> {
  let res;
  try {
    res = await factory(path, { method, body });
  } catch (e) {
    unstable_rethrow(e); // factory() may redirect to login
    return { error: "The server had a problem. Try again." };
  }
  if (res.status === 401) redirect("/");
  refresh();
  if (res.status >= 400) return { error: typeof res.data === "string" && res.data ? cap(res.data) : "Couldn't save." };
  return { error: null };
}

export async function createFolder(projectId: Id, path: string) {
  return fileCall(`${p(projectId)}/folders`, "POST", { path: String(path) });
}

// recursive: a folder with everything in it (the UI confirms the count first).
export async function deleteFile(projectId: Id, path: string, recursive: boolean = false) {
  return fileCall(`${p(projectId)}/files?path=${seg(path)}${recursive ? "&recursive=1" : ""}`, "DELETE");
}

// Rename or move a file or folder; attachments follow (files.md ADR-F1).
export async function moveFile(projectId: Id, from: string, to: string) {
  return fileCall(`${p(projectId)}/files/move`, "POST", { from: String(from), to: String(to) });
}

export async function attachFile(projectId: Id, taskId: Id, path: string) {
  return fileCall(`${p(projectId)}/tasks/${seg(taskId)}/attachments`, "POST", { path: String(path) });
}

export async function detachFile(projectId: Id, taskId: Id, path: string) {
  return fileCall(`${p(projectId)}/tasks/${seg(taskId)}/attachments?path=${seg(path)}`, "DELETE");
}
