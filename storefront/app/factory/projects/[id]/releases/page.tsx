import { RocketIcon } from "lucide-react";
import Link from "next/link";
import { notFound, redirect } from "next/navigation";

import { When } from "@/components/factory/activity/activity-row";
import { LiveRefresh } from "@/components/factory/activity/live-refresh";
import { CopyMarkdown } from "@/components/factory/releases/copy-markdown";
import { shortSha, type Release } from "@/components/factory/releases/model";
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { factory } from "@/lib/auth";

export const metadata = { title: "Releases | Oido Software Factory" };

const LINK = "text-primary underline-offset-4 hover:underline";

export default async function ReleasesPage({ params }: PageProps<"/factory/projects/[id]/releases">) {
  const { id } = await params;
  const res = await factory<{ releases: Release[] }>(`/projects/${encodeURIComponent(id)}/releases`);
  if (res.status === 401) redirect("/");
  if (res.status === 404) notFound();
  const releases = res.status === 200 ? res.data!.releases : null;

  return (
    <div className="mx-auto flex w-full max-w-5xl flex-col gap-6">
      <LiveRefresh projectId={id} />
      <div className="flex flex-col gap-1">
        <h1 className="min-w-0 break-words text-3xl font-semibold tracking-tight">Releases</h1>
        <p className="text-muted-foreground">What each production deployment shipped. A ticket is listed once, in the first release that had it.</p>
      </div>
      {!releases ? (
        <p className="text-destructive">Couldn&apos;t load the releases. Try again in a moment.</p>
      ) : releases.length === 0 ? (
        <Empty className="border">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <RocketIcon />
            </EmptyMedia>
            <EmptyTitle>No releases yet</EmptyTitle>
            <EmptyDescription>
              The next successful GitHub deployment to production appears here. Map the production environment to a column in{" "}
              <Link href={`/factory/projects/${id}/settings`}>Settings</Link> first.
            </EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : (
        releases.map((r) => <ReleaseCard key={r.id} projectId={id} release={r} />)
      )}
    </div>
  );
}

function ReleaseCard({ projectId, release: r }: { projectId: string; release: Release }) {
  return (
    <Card id={r.id} className="scroll-mt-6">
      <CardHeader>
        <CardTitle>
          <h2>
            {r.repo}{" "}
            <a href={`https://github.com/${r.repo}/commit/${r.sha}`} target="_blank" rel="noreferrer noopener" className={`font-mono ${LINK}`}>
              {shortSha(r.sha)}
            </a>
          </h2>
        </CardTitle>
        <CardDescription>
          <When iso={r.deployed_at} />
          {/^https?:\/\//.test(r.url) && (
            <>
              {" · "}
              <a href={r.url} target="_blank" rel="noreferrer noopener" className={LINK}>
                View deployment
              </a>
            </>
          )}
        </CardDescription>
        <CardAction>
          <CopyMarkdown release={r} />
        </CardAction>
      </CardHeader>
      <CardContent className="flex flex-col gap-4 text-sm">
        {r.tasks.length ? (
          <ul className="flex flex-col gap-2" aria-label="Tickets shipped">
            {r.tasks.map((t) => (
              <li key={t.task_id}>
                <Link href={`/factory/projects/${projectId}/board?task=${encodeURIComponent(t.key)}`} className={LINK}>
                  {t.key} {t.title}
                </Link>
                {t.prs.map((p) => (
                  <span key={p.number} className="block text-muted-foreground">
                    <a href={p.url} target="_blank" rel="noreferrer noopener" className="underline-offset-4 hover:underline">
                      #{p.number} {p.title}
                    </a>
                    {p.merged_by && `, merged by ${p.merged_by}`}
                  </span>
                ))}
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-muted-foreground">No new tickets in this deployment.</p>
        )}
        <p className="text-muted-foreground">
          Rollback target:{" "}
          {r.previous_sha && r.compare_url ? (
            <>
              <code className="font-mono">{shortSha(r.previous_sha)}</code>, the previous release (
              <a href={r.compare_url} target="_blank" rel="noreferrer noopener" className={LINK}>
                compare on GitHub
              </a>
              )
            </>
          ) : (
            "none, no earlier release is known"
          )}
        </p>
      </CardContent>
    </Card>
  );
}
