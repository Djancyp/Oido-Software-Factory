import Link from "next/link";

import { ActivityRow } from "@/components/factory/activity/activity-row";
import type { ActivityPage } from "@/components/factory/activity/model";
import { Button } from "@/components/ui/button";
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";

// The overview's short preview; the full, filterable feed is the Activity page.
export function RecentActivity({ projectId, page }: { projectId: string; page: ActivityPage }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>Recent activity</CardTitle>
        <CardDescription>The latest things people, agents, GitHub and triage did here.</CardDescription>
        <CardAction>
          <Button variant="outline" size="sm" render={<Link href={`/factory/projects/${projectId}/activity`} />} nativeButton={false}>
            View all activity
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent>
        {page.events.length === 0 ? (
          <p className="text-muted-foreground">Nothing here yet.</p>
        ) : (
          <ol aria-label="Recent project activity" className="flex flex-col gap-3">
            {page.events.map((e) => (
              <ActivityRow key={e.id} e={e} projectId={projectId} />
            ))}
          </ol>
        )}
      </CardContent>
    </Card>
  );
}
