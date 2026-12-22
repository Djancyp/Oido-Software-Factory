"use client";

import { useEffect, useState } from "react";

import { describe, quote, type ActivityEvent } from "@/components/factory/activity/model";

const ACTOR_LABEL: Record<string, string> = { github: "GitHub", triage: "Triage", system: "Factory" };

// Local time, formatted in the browser only: the server renders in its own
// time zone, so the first paint shows nothing rather than a wrong hour.
const SHORT: Intl.DateTimeFormatOptions = { dateStyle: "medium", timeStyle: "short" };
export function When({ iso, options = SHORT }: { iso: string; options?: Intl.DateTimeFormatOptions }) {
  const [text, setText] = useState("");
  useEffect(() => setText(new Date(iso).toLocaleString(undefined, options)), [iso, options]);
  return <time dateTime={iso}>{text}</time>;
}

// One audit event: actor, linked description, time, quoted agent text and the
// PR link. Shared by the overview preview and the activity page.
export function ActivityRow({ e, projectId }: { e: ActivityEvent; projectId: string }) {
  const said = quote(e);
  const href = e.task_key && `/factory/projects/${projectId}/board?task=${encodeURIComponent(e.task_key)}`;
  return (
    <li className="flex flex-col gap-0.5 text-sm">
      <span>
        <span className="font-medium">{ACTOR_LABEL[e.actor_kind ?? ""] ?? e.actor_name}</span>{" "}
        {href ? (
          <a href={href} className="hover:underline">
            {describe(e)}
          </a>
        ) : (
          describe(e)
        )}
        <span className="text-muted-foreground">
          {" · "}
          <When iso={e.created_at} />
        </span>
      </span>
      {/* agent-written text: shown as plain text, never as markup */}
      {said && <span className="line-clamp-3 whitespace-pre-wrap text-muted-foreground">{said}</span>}
      {e.detail?.pr_url && e.action === "agent.complete" && (
        <a href={e.detail.pr_url} target="_blank" rel="noreferrer noopener" className="w-fit text-xs text-primary hover:underline">
          {e.detail.pr_url}
        </a>
      )}
    </li>
  );
}
