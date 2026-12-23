"use server";

import { refresh, revalidatePath } from "next/cache";
import { redirect } from "next/navigation";

import { factory, updateSettings } from "@/lib/auth";
import themes from "@/lib/themes.json";

// Each action is a public POST endpoint: factory() re-verifies the session and
// the factory service scopes every query to that user, so ids from the form
// can't reach someone else's project.

type FormError = { error: string | null };

const seg = (v: unknown) => encodeURIComponent(String(v ?? ""));

function signedOut(status: number) {
  if (status === 401) redirect("/");
}

// Called from the new-project modal. repoId is optional; the repo is linked through
// the same granted/unsuspended checks as addRepo. Returns only on error.
export async function createProject(name: string, repoId?: string | null): Promise<{ error: string }> {
  name = String(name ?? "").trim();
  if (!name) return { error: "Give the project a name." };
  if (name.length > 100) return { error: "Project names can be at most 100 characters." };
  const { status, data } = await factory<{ id: string } | string>("/projects", { method: "POST", body: { name } });
  signedOut(status);
  if (status === 409) return { error: "You already have a project with this name." };
  if (status !== 201) return { error: typeof data === "string" && data ? data : "Couldn't create the project." };

  const id = (data as { id: string }).id;
  let repoFailed = false;
  if (repoId) {
    const res = await factory(`/projects/${seg(id)}/repos/${seg(repoId)}`, { method: "PUT" });
    signedOut(res.status);
    repoFailed = res.status !== 204;
  }
  revalidatePath("/factory", "layout"); // sidebar project list
  // The project exists either way; if the repo couldn't be linked, land on settings to add it.
  redirect(`/factory/projects/${id}${repoFailed ? "/settings?repo=failed" : ""}`);
}

export async function deleteProject(formData: FormData) {
  const { status } = await factory(`/projects/${seg(formData.get("id"))}`, { method: "DELETE" });
  signedOut(status);
  revalidatePath("/factory", "layout");
  redirect("/factory"); // 404 = already gone, same outcome
}

export async function addRepo(_prev: unknown, formData: FormData): Promise<FormError> {
  const id = seg(formData.get("id"));
  const { status } = await factory(`/projects/${id}/repos/${seg(formData.get("repo_id"))}`, { method: "PUT" });
  signedOut(status);
  if (status !== 204) return { error: "That repository isn't available to you any more. Reload and try again." };
  refresh();
  return { error: null };
}

export async function removeRepo(formData: FormData) {
  const id = seg(formData.get("id"));
  const { status } = await factory(`/projects/${id}/repos/${seg(formData.get("repo_id"))}`, { method: "DELETE" });
  signedOut(status);
  refresh();
}

const themeSlugs = new Set(["system", ...themes.map((t) => t.slug)]);

export async function setTheme(theme: string): Promise<FormError> {
  if (!themeSlugs.has(theme)) return { error: "Unknown theme." };
  const status = await updateSettings({ theme });
  signedOut(status);
  if (status !== 200) return { error: "Couldn't save the theme." };
  revalidatePath("/factory", "layout"); // theme lives on the layout
  return { error: null };
}

// GitHub issue sync (docs/architecture/github-issues.md). Return { error }.
export async function setIssuesSync(projectId: string, repoId: string | number, on: boolean): Promise<FormError> {
  const { status, data } = await factory<string>(`/projects/${seg(projectId)}/repos/${seg(repoId)}`, {
    method: "PATCH",
    body: { issues_sync: Boolean(on) },
  });
  signedOut(status);
  refresh();
  if (status === 202 || status === 204) return { error: null };
  if (status === 409) return { error: "Another project already syncs this repository's issues." };
  if (status === 503) return { error: "Issue sync isn't set up on this server." };
  return { error: typeof data === "string" && data ? data : "Couldn't change issue sync." };
}

// Branch agent PRs in this repo target; empty → null → the repo's default branch.
export async function setBaseBranch(projectId: string, repoId: string | number, branch: string): Promise<FormError> {
  const value = String(branch ?? "").trim();
  const { status, data } = await factory<string>(`/projects/${seg(projectId)}/repos/${seg(repoId)}`, {
    method: "PATCH",
    body: { base_branch: value === "" ? null : value },
  });
  signedOut(status);
  refresh();
  if (status === 200 || status === 204) return { error: null };
  if (status === 404) return { error: "Only the project owner can change this repository." };
  return { error: typeof data === "string" && data ? data.trim() : "Couldn't save the PR base branch." };
}

export async function resyncRepo(projectId: string, repoId: string | number): Promise<FormError> {
  const { status } = await factory(`/projects/${seg(projectId)}/repos/${seg(repoId)}/resync`, { method: "POST" });
  signedOut(status);
  refresh();
  return status === 202 ? { error: null } : { error: "Couldn't start a resync. Is issue sync on?" };
}
