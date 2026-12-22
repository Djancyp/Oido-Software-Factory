import { TriangleAlertIcon } from "lucide-react";
import { redirect } from "next/navigation";

import { ApproveForm } from "@/components/connect/approve-form";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import type { ReactNode } from "react";

import { factory, getMe } from "@/lib/auth";
import type { AgentLogin, Project } from "@/lib/types";

export const metadata = { title: "Connect an agent | Oido Software Factory" };

// `osf login` sends people here (OSF-3). Outside /factory on purpose: that
// layout sends signed-out visitors to "/" and would drop the code.
const CODE = /^[A-HJ-NP-Z2-9]{4}-?[A-HJ-NP-Z2-9]{4}$/;

function Shell({ children }: { children: ReactNode }) {
  return (
    <div className="mx-auto flex min-h-svh max-w-lg flex-col justify-center gap-6 px-5 py-12">
      <a href="/" className="text-[17px] font-semibold tracking-tight">
        Oido Software Factory
      </a>
      {children}
    </div>
  );
}

function Gone({ title, children }: { title: string; children: ReactNode }) {
  return (
    <Shell>
      <Empty className="border">
        <EmptyHeader>
          <EmptyTitle>{title}</EmptyTitle>
          <EmptyDescription>{children}</EmptyDescription>
        </EmptyHeader>
        <EmptyContent>
          <Button variant="outline" render={<a href="/docs/agents" />} nativeButton={false}>
            How to connect an agent
          </Button>
        </EmptyContent>
      </Empty>
    </Shell>
  );
}

const when = (iso: string) => new Date(iso).toISOString().slice(11, 16) + " UTC";

export default async function ConnectPage({ searchParams }: PageProps<"/connect">) {
  const sp = await searchParams;
  if (sp.denied) return <Gone title="Request denied">Nothing was connected. You can close this page.</Gone>;
  const raw = String(sp.code ?? "").toUpperCase();
  if (!CODE.test(raw)) return <Gone title="No request code">Run osf login in a terminal and open the link it shows.</Gone>;
  const code = raw.replace("-", "");
  const shown = `${code.slice(0, 4)}-${code.slice(4)}`;

  const me = await getMe();
  if (!me) redirect(`/api/auth/github?next=${encodeURIComponent(`/connect?code=${shown}`)}`);

  const [login, projects] = await Promise.all([factory<AgentLogin>(`/agent-logins/${code}`), factory<Project[]>("/projects")]);
  if (login.status === 401) redirect(`/api/auth/github?next=${encodeURIComponent(`/connect?code=${shown}`)}`);
  if (login.status !== 200) {
    return <Gone title="This request expired">Codes last 10 minutes and work once. Run osf login again.</Gone>;
  }
  const data = login.data!;
  const c = data.client ?? {};
  const machine = [c.runtime, c.model].filter(Boolean).join(" · ");
  const list = (projects.status === 200 && projects.data) || [];

  return (
    <Shell>
      <div>
        <h1 className="text-2xl font-semibold tracking-tight">Connect an agent</h1>
        <p className="mt-2 text-muted-foreground">
          A machine asked to work tickets as <strong className="text-foreground">{me.name || me.github_login}</strong>.
        </p>
      </div>

      <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 rounded-lg border p-4 text-sm">
        <dt className="text-muted-foreground">Code</dt>
        <dd className="font-mono font-medium">{shown}</dd>
        <dt className="text-muted-foreground">Machine</dt>
        <dd>{c.host || "unknown"}</dd>
        {c.repo && (
          <>
            <dt className="text-muted-foreground">Repo</dt>
            <dd className="font-mono">{c.repo}</dd>
          </>
        )}
        {machine && (
          <>
            <dt className="text-muted-foreground">Agent</dt>
            <dd>{machine}</dd>
          </>
        )}
        {c.osf && (
          <>
            <dt className="text-muted-foreground">osf</dt>
            <dd>{c.osf}</dd>
          </>
        )}
        <dt className="text-muted-foreground">Requested</dt>
        <dd>
          {when(data.created_at)}, expires {when(data.expires_at)}
        </dd>
      </dl>
      <p className="-mt-3 text-xs text-muted-foreground">As the machine reports itself. Not verified.</p>

      <Alert>
        <TriangleAlertIcon />
        <AlertTitle>Only approve if you just ran osf login yourself</AlertTitle>
        <AlertDescription>
          Check the code matches your terminal. If someone sent you this link, deny it: approving gives their machine
          access to your project.
        </AlertDescription>
      </Alert>

      {list.length === 0 ? (
        <Empty className="border">
          <EmptyHeader>
            <EmptyTitle>No projects yet</EmptyTitle>
            <EmptyDescription>Create a project first, then run osf login again.</EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : (
        <ApproveForm
          code={code}
          projects={list}
          suggestedId={data.suggested_project_id ?? undefined}
          defaultName={(c.host || "agent").slice(0, 50)}
        />
      )}
    </Shell>
  );
}
