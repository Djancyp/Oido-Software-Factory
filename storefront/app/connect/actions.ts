"use server";

import { redirect } from "next/navigation";

import { factory } from "@/lib/auth";

// Approve or deny an `osf login` request (OSF-3). factory() re-verifies the
// session; the factory only approves for a project the caller is a member of.

const code = (v: unknown) => encodeURIComponent(String(v ?? "").slice(0, 20));

export async function approveLogin(
  _prev: unknown,
  formData: FormData,
): Promise<{ done?: "approved"; error?: string }> {
  const c = code(formData.get("code"));
  const name = String(formData.get("name") ?? "").trim();
  const project_id = String(formData.get("project_id") ?? "");
  const tasks_write = formData.get("tasks_write") === "on";
  const { status, data } = await factory<string>(`/agent-logins/${c}/approve`, {
    method: "POST",
    body: { project_id, name, tasks_write },
  });
  if (status === 401) redirect("/");
  if (status === 204) return { done: "approved" };
  if (status === 404) return { error: "This request expired or was already answered. Run osf login again." };
  return { error: typeof data === "string" && data ? data : "Couldn't approve the request." };
}

export async function denyLogin(formData: FormData) {
  const { status } = await factory(`/agent-logins/${code(formData.get("code"))}/deny`, { method: "POST" });
  if (status === 401) redirect("/");
  redirect("/connect?denied=1");
}
