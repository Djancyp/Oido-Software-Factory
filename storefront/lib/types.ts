// Factory response shapes, hand-mirrored from factory/internal/api (no spec
// to generate from; see docs/architecture/storefront-typescript.md). Board
// payload types live in components/factory/board/model.ts.

import type { Watchdog } from "@/components/factory/flags";

// GET /projects (list) and GET /projects/{id} .project (store.Project).
export type Project = {
  id: string;
  owner_id: string;
  name: string;
  key: string;
  created_at: string;
  updated_at: string;
  next_task_number: number;
  protected_paths: string[];
  check_categories: Record<string, "static" | "dynamic" | "other">; // check run name (lower case) →
  auto_approve: boolean;
  main_gate?: boolean; // code claims pause while the base branch's CI is red (pipeline.md ADR-P10)
  auto_merge_enabled: boolean;
  auto_merge_max_blast: "low" | "medium" | "high";
  auto_merge_require_approval: boolean;
  auto_merge_method: "merge" | "squash" | "rebase";
  filing_per_token: number;
  filing_per_project: number;
  close_on?: "merge" | "deploy" | "manual"; // what closes a task's GitHub issue (board.md ADR-B09)
  watchdog?: Watchdog; // when a ticket counts as stuck (agent-queue.md ADR-Q10); absent on older servers
};

// GET /projects/{id} .repos (store.ListProjectReposRow).
export type ProjectRepo = {
  repo_id: number;
  full_name: string;
  private: boolean;
  installation_id: number;
  description: string | null;
  stargazers_count: number;
  forks_count: number;
  language: string | null;
  languages: Record<string, number> | null; // language → bytes
  issues_sync: boolean;
  issues_synced_at: string | null;
  issues_sync_error: string | null;
  base_branch: string | null; // branch agent PRs target; null → the repo's default branch
};

// GET /projects/{id}/members (store.ListMembersRow).
export type Member = {
  id: string;
  name: string;
  avatar_url: string | null;
  login: string;
  added_at: string;
  owner: boolean;
};

// GET /projects/{id}/agent-tokens (store.ListAgentTokensRow).
export type AgentToken = {
  id: string;
  name: string;
  created_at: string;
  last_used_at: string | null;
  revoked_at: string | null;
  user_id: string;
  user_name: string;
  mine: boolean;
  // May edit tickets of the project over /agent/tasks (agent-queue.md ADR-Q09).
  tasks_write: boolean;
};

// GET /projects/{id}/triage.
export type TriageSettings = { available: boolean; enabled: boolean; auto_apply: boolean };

// What client components get back from a server action.
export type ActionResult = { error?: string | null } | undefined;

// What an agent reports about itself (factory api/agent.go clientInfo); unverified.
export type AgentClient = { osf?: string; runtime?: string; model?: string; host?: string; repo?: string };

// GET /agent-logins/{code}. suggested_project_id: the one project of yours that has client.repo.
export type AgentLogin = {
  client: AgentClient | null;
  created_at: string;
  expires_at: string;
  suggested_project_id?: string | null;
};

// GET /projects/{id}/files entries (factory internal/files Entry).
export type FileEntry = { name: string; path: string; size?: number; modified?: string };

// A task's checklist item (store.ChecklistItem), in list order.
export type ChecklistItem = { id: string; text: string; done: boolean; position: string };

// A task's attachment (factory api/files.go attachmentJSON).
export type Attachment = { path: string; name: string; size: number; missing?: boolean; attached_at: string };
