"use server";

import { refresh, revalidatePath } from "next/cache";
import { redirect } from "next/navigation";

import { factory } from "@/lib/auth";

// Each action is a public POST endpoint: factory() re-verifies the session and
// the factory service scopes every query to that user, so ids from the form
// can't reach someone else's project.

const seg = (v) => encodeURIComponent(String(v ?? ""));

function signedOut(status) {
  if (status === 401) redirect("/");
}

export async function createProject(_prev, formData) {
  const name = String(formData.get("name") ?? "");
  const { status, data } = await factory("/projects", { method: "POST", body: { name } });
  signedOut(status);
  if (status === 201) {
    revalidatePath("/factory", "layout"); // sidebar project list
    redirect(`/factory/projects/${data.id}`);
  }
  if (status === 409) return { name, error: "You already have a project with this name." };
  return { name, error: typeof data === "string" && data ? data : "Couldn't create the project." };
}

export async function deleteProject(formData) {
  const { status } = await factory(`/projects/${seg(formData.get("id"))}`, { method: "DELETE" });
  signedOut(status);
  revalidatePath("/factory", "layout");
  redirect("/factory"); // 404 = already gone, same outcome
}

export async function addRepo(_prev, formData) {
  const id = seg(formData.get("id"));
  const { status } = await factory(`/projects/${id}/repos/${seg(formData.get("repo_id"))}`, { method: "PUT" });
  signedOut(status);
  if (status !== 204) return { error: "That repository isn't available to you any more. Reload and try again." };
  refresh();
  return { error: null };
}

export async function removeRepo(formData) {
  const id = seg(formData.get("id"));
  const { status } = await factory(`/projects/${id}/repos/${seg(formData.get("repo_id"))}`, { method: "DELETE" });
  signedOut(status);
  refresh();
}
