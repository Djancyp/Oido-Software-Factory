"use client";

import { ListChecksIcon } from "lucide-react";
import { useState, useTransition } from "react";

import { setCheckCategories } from "@/app/factory/projects/[id]/board/actions";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Textarea } from "@/components/ui/textarea";

// Owner setting (pipeline.md section 5): which CI check runs count as static
// or dynamic, where the name-keyword default gets it wrong.
export function CheckCategories({ projectId, categories }: { projectId: string; categories: Record<string, string> }) {
  const [pending, start] = useTransition();
  const [error, setError] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        const text = String(new FormData(e.currentTarget).get("categories") ?? "");
        start(async () => {
          setError(null);
          setSaved(false);
          const res = await setCheckCategories(projectId, text);
          if (res.error) setError(res.error);
          else setSaved(true);
        });
      }}
    >
      <Field data-invalid={error ? true : undefined}>
        <FieldLabel htmlFor="check-categories">Check categories</FieldLabel>
        <Textarea
          id="check-categories"
          name="categories"
          rows={4}
          defaultValue={Object.entries(categories)
            .map(([name, c]) => `${name}: ${c}`)
            .join("\n")}
          placeholder={"node (web): dynamic\nsecurity scan: static"}
          className="font-mono"
          aria-describedby="check-categories-desc"
        />
        <FieldDescription id="check-categories-desc">
          One <code className="font-mono">check name: static</code>, <code className="font-mono">dynamic</code> or{" "}
          <code className="font-mono">other</code> per line. By default a check whose name says lint, typecheck, vet,
          CodeQL or the like is static, one that says test, coverage, e2e or ZAP is dynamic, and anything else is other:
          it still sends the task back when it fails, but shows under neither.
        </FieldDescription>
        <FieldError>{error}</FieldError>
        <div className="flex items-center gap-3">
          <Button type="submit" variant="outline" disabled={pending}>
            <ListChecksIcon data-icon="inline-start" />
            Save categories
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
