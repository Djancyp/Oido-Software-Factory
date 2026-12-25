"use client";

import { CircleAlertIcon } from "lucide-react";
import { useEffect, useState } from "react";

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";

import type { MainRed } from "./model";

// In the viewer's time zone, so only after hydration.
function Since({ iso }: { iso: string }) {
  const [text, setText] = useState("");
  useEffect(() => setText(new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" })), [iso]);
  return text ? <time dateTime={iso}> since {text}</time> : null;
}

// Main-green gate (pipeline.md ADR-P10): one line per repo whose base branch fails CI.
export function MainRedBanner({ repos, paused }: { repos: MainRed[]; paused: boolean }) {
  if (!repos.length) return null;
  return (
    <Alert>
      <CircleAlertIcon />
      <AlertTitle>
        {repos.map((r) => (
          <div key={r.repo}>
            {r.branch || "main"} is red in {r.repo}
            <Since iso={r.since} />
            {r.url && (
              <>
                {" · "}
                <a href={r.url} target="_blank" rel="noreferrer">
                  failing run<span className="sr-only"> in {r.repo}</span>
                </a>
              </>
            )}
          </div>
        ))}
      </AlertTitle>
      <AlertDescription>
        {paused
          ? "Coding tasks there wait until CI is green again. Tag the task that fixes it fixes-main and it is handed out first."
          : "The main-green gate is off, so coding tasks are still handed out."}
      </AlertDescription>
    </Alert>
  );
}
