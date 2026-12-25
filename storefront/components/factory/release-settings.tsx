"use client";

import { RocketIcon } from "lucide-react";
import { useState, useTransition } from "react";

import { setCloseOn, setDeployEnvs } from "@/app/factory/projects/[id]/board/actions";
import type { CloseOn, Status } from "@/components/factory/board/model";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel, FieldLegend, FieldSet } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";

// One line each: what closes the linked GitHub issue (board.md ADR-B09).
export const CLOSE_ON: Record<CloseOn, { label: string; help: string }> = {
  merge: { label: "On merge", help: "A merged PR moves its task straight to done and closes the issue." },
  deploy: {
    label: "On deploy",
    help: "A merged PR moves its task to the “merged” column; deploys move it on, and the issue closes when it reaches done (Released).",
  },
  manual: { label: "Manually", help: "A merged PR moves its task to the “merged” column; a person moves it on, and the issue closes when it reaches done." },
};

// Owner setting (OSF-127/128/130): close_on, and which column each deploy
// environment moves its tasks to (todo columns can't receive deploys).
export function ReleaseSettings({ projectId, closeOn, statuses }: { projectId: string; closeOn: CloseOn; statuses: Status[] }) {
  const [pending, start] = useTransition();
  const [error, setError] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);
  const [mode, setMode] = useState<CloseOn>(closeOn);
  const columns = statuses.filter((s) => s.category !== "todo");
  const onMerge = statuses.find((s) => s.on_merge);
  return (
    <form
      // Uncontrolled env inputs: remount when the saved settings change, so defaults track the server.
      key={`${closeOn}|${columns.map((s) => `${s.id}:${s.deploy_env ?? ""}`).join(",")}`}
      onSubmit={(e) => {
        e.preventDefault();
        const f = new FormData(e.currentTarget);
        const envs: Record<string, string> = {};
        for (const s of columns) {
          const v = String(f.get(`env-${s.id}`) ?? "").trim();
          if (v !== (s.deploy_env ?? "")) envs[s.id] = v;
        }
        start(async () => {
          setError(null);
          setSaved(false);
          let res = mode !== closeOn ? await setCloseOn(projectId, mode) : { error: null };
          if (!res.error && Object.keys(envs).length) res = await setDeployEnvs(projectId, envs);
          if (res.error) setError(res.error);
          else setSaved(true);
        });
      }}
    >
      <FieldGroup>
        <Field data-invalid={error ? true : undefined}>
          <FieldLabel htmlFor="close-on">Close GitHub issues</FieldLabel>
          <NativeSelect id="close-on" value={mode} onChange={(e) => setMode(e.currentTarget.value as CloseOn)} aria-describedby="close-on-desc">
            {Object.entries(CLOSE_ON).map(([v, o]) => (
              <NativeSelectOption key={v} value={v}>
                {o.label}
              </NativeSelectOption>
            ))}
          </NativeSelect>
          <FieldDescription id="close-on-desc">
            {CLOSE_ON[mode].help}
            {mode !== "merge" && !onMerge && " No column is marked “Merged PRs land here” yet (column settings on the board), so merges still go to done."}
          </FieldDescription>
        </Field>
        <FieldSet>
          <FieldLegend variant="label">Deploy environments</FieldLegend>
          <FieldDescription>
            A successful GitHub deployment to an environment moves the merged tasks it contains to that column, forward
            only. Leave empty for none. Names match ignoring case, e.g. <code className="font-mono">staging</code>,{" "}
            <code className="font-mono">production</code>.
          </FieldDescription>
          <div className="grid gap-3 sm:grid-cols-2">
            {columns.map((s) => (
              <Field key={s.id}>
                <FieldLabel htmlFor={`env-${s.id}`} className="font-normal">
                  <span className="size-2 rounded-full" style={{ backgroundColor: s.color }} aria-hidden />
                  {s.name}
                </FieldLabel>
                <Input id={`env-${s.id}`} name={`env-${s.id}`} maxLength={100} defaultValue={s.deploy_env ?? ""} placeholder="No environment" />
              </Field>
            ))}
          </div>
        </FieldSet>
        <FieldError>{error}</FieldError>
        <div className="flex items-center gap-3">
          <Button type="submit" variant="outline" disabled={pending}>
            <RocketIcon data-icon="inline-start" />
            Save release settings
          </Button>
          {saved && (
            <span role="status" className="text-sm text-muted-foreground">
              Saved.
            </span>
          )}
        </div>
      </FieldGroup>
    </form>
  );
}
