"use client";

import { ShieldIcon } from "lucide-react";
import { useState, useTransition } from "react";

import { setProtectedPaths } from "@/app/factory/projects/[id]/board/actions";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Textarea } from "@/components/ui/textarea";

// Owner setting (pipeline.md step 3): refined tasks touching these paths wait
// for a member's approval before coding agents take them.
export function ProtectedPaths({ projectId, paths }: { projectId: string; paths: string[] }) {
  const [pending, start] = useTransition();
  const [error, setError] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        const text = String(new FormData(e.currentTarget).get("paths") ?? "");
        start(async () => {
          setError(null);
          setSaved(false);
          const res = await setProtectedPaths(projectId, text);
          if (res.error) setError(res.error);
          else setSaved(true);
        });
      }}
    >
      <Field data-invalid={error ? true : undefined}>
        <FieldLabel htmlFor="protected-paths">Protected paths</FieldLabel>
        <Textarea
          id="protected-paths"
          name="paths"
          rows={4}
          defaultValue={paths.join("\n")}
          placeholder={"db/migrations/\nauth/\n.github/workflows/"}
          className="font-mono"
          aria-describedby="protected-paths-desc"
        />
        <FieldDescription id="protected-paths-desc">
          One repo-relative path per line. A refined task whose changes touch one of these, or with a high blast
          radius, waits for a member&apos;s approval. Everything else goes straight to coding agents.
        </FieldDescription>
        <FieldError>{error}</FieldError>
        <div className="flex items-center gap-3">
          <Button type="submit" variant="outline" disabled={pending}>
            <ShieldIcon data-icon="inline-start" />
            Save paths
          </Button>
          {saved && (
            <span role="status" className="text-sm text-muted-foreground">
              Saved.
            </span>
          )}
        </div>
      </Field>
    </form>
  );
}
