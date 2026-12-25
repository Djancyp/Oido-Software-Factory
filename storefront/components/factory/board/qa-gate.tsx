"use client";

import { CheckIcon, RocketIcon, Undo2Icon } from "lucide-react";
import { useRef, useState } from "react";

import { qaTask, releaseTask, tickAcceptance, type Result } from "@/app/factory/projects/[id]/board/actions";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "cn";

import type { AcceptanceItem, ReleaseStep } from "./model";

type Run = (fn: () => Promise<Result | undefined>) => void;

// The refiner's done criteria, ticked off by a person (board.md ADR-B12).
export function Acceptance({ projectId, taskId, items, disabled, run }: { projectId: string; taskId: string; items: AcceptanceItem[]; disabled: boolean; run: Run }) {
  if (!items.length) return null;
  return (
    <Field>
      <FieldLabel id="task-acceptance-label">
        Acceptance criteria
        <span className="font-normal text-muted-foreground tabular-nums">
          {items.filter((i) => i.done).length}/{items.length}
          <span className="sr-only"> met</span>
        </span>
      </FieldLabel>
      <ul className="flex flex-col gap-2 text-sm" aria-labelledby="task-acceptance-label">
        {items.map((it) => (
          <li key={it.ord} className="flex items-start gap-2">
            <Checkbox
              id={`acceptance-${it.ord}`}
              className="mt-0.5"
              checked={it.done}
              readOnly={disabled} // not disabled: a save must not drop keyboard focus
              onCheckedChange={(done) => run(() => tickAcceptance(projectId, taskId, it.ord, done))}
            />
            <label htmlFor={`acceptance-${it.ord}`} className={cn("min-w-0 break-words", it.done && "text-muted-foreground")}>
              {it.text}
            </label>
          </li>
        ))}
      </ul>
    </Field>
  );
}

// QA approve / QA fail / Mark released, by the task's column. Stays mounted
// when the task leaves the release columns, so the result is announced and
// focus has somewhere to go once the pressed button is gone.
export function QAGate({
  projectId,
  taskId,
  step,
  unticked,
  owner,
  statusName,
  disabled,
  run,
}: {
  projectId: string;
  taskId: string;
  step: ReleaseStep | null;
  unticked: number; // acceptance criteria not ticked yet
  owner: boolean;
  statusName: (statusId: string) => string;
  disabled: boolean;
  run: Run;
}) {
  const [note, setNote] = useState("");
  const [reason, setReason] = useState("");
  const [invalid, setInvalid] = useState<{ field: "note" | "reason" | "criteria"; text: string } | null>(null);
  const [result, setResult] = useState("");
  const region = useRef<HTMLElement>(null);
  const noteRef = useRef<HTMLTextAreaElement>(null);
  const reasonRef = useRef<HTMLInputElement>(null);

  const send = (call: () => Promise<Result>, done: string) => {
    setInvalid(null);
    setResult("");
    run(async () => {
      const res = await call();
      if (!res.error) {
        setNote("");
        setReason("");
        setResult(done);
        region.current?.focus();
      }
      return res;
    });
  };
  const pass = () => {
    if (unticked > 0 && !owner) {
      return setInvalid({ field: "criteria", text: "Tick every acceptance criterion first. Only the project owner can override." });
    }
    if (unticked > 0 && !reason.trim()) {
      setInvalid({ field: "reason", text: "Tick every acceptance criterion, or give a reason to override." });
      return reasonRef.current?.focus();
    }
    send(
      () => qaTask(projectId, taskId, { result: "pass", note, override: unticked > 0 ? reason : "" }),
      step?.passTo ? `QA passed. Moved to ${statusName(step.passTo)}.` : "QA passed.",
    );
  };
  const fail = () => {
    if (!note.trim()) {
      setInvalid({ field: "note", text: "Say what failed: the next coding agent gets this note." });
      return noteRef.current?.focus();
    }
    send(() => qaTask(projectId, taskId, { result: "fail", note }), "QA failed. The task went back with your note.");
  };

  if (!step && !result) return null;
  const errorOf = (field: string) => invalid?.field === field && <FieldError id={`qa-${field}-error`}>{invalid.text}</FieldError>;
  return (
    <section ref={region} tabIndex={-1} aria-label="QA and release" className="flex flex-col gap-4 rounded-lg border p-4 outline-none focus-visible:ring-3 focus-visible:ring-ring/50">
      <h3 className="text-base font-semibold">QA and release</h3>
      <p role="status" className={cn("text-sm", !result && "sr-only")}>
        {result}
      </p>
      {step && (
        <>
          <Field data-invalid={invalid?.field === "note" || undefined}>
            <FieldLabel htmlFor="qa-note">QA note</FieldLabel>
            <Textarea
              id="qa-note"
              ref={noteRef}
              rows={3}
              maxLength={4000}
              value={note}
              onChange={(e) => setNote(e.currentTarget.value)}
              aria-invalid={invalid?.field === "note" || undefined}
              aria-describedby={invalid?.field === "note" ? "qa-note-desc qa-note-error" : "qa-note-desc"}
            />
            <FieldDescription id="qa-note-desc">Required to fail QA. Failing sends the task back to coding agents with this note.</FieldDescription>
            {errorOf("note")}
          </Field>
          {step.canPass && unticked > 0 && owner && (
            <Field data-invalid={invalid?.field === "reason" || undefined}>
              <FieldLabel htmlFor="qa-override">Reason to override</FieldLabel>
              <Input
                id="qa-override"
                ref={reasonRef}
                maxLength={4000}
                value={reason}
                onChange={(e) => setReason(e.currentTarget.value)}
                aria-invalid={invalid?.field === "reason" || undefined}
                aria-describedby={invalid?.field === "reason" ? "qa-override-desc qa-reason-error" : "qa-override-desc"}
              />
              <FieldDescription id="qa-override-desc">
                {unticked} acceptance {unticked === 1 ? "criterion isn't" : "criteria aren't"} ticked. As the owner you can approve anyway.
              </FieldDescription>
              {errorOf("reason")}
            </Field>
          )}
          {errorOf("criteria")}
          <div className="flex flex-wrap gap-2">
            {step.canPass && (
              <Button size="sm" focusableWhenDisabled disabled={disabled} onClick={pass}>
                <CheckIcon data-icon="inline-start" />
                QA approve
              </Button>
            )}
            {step.canRelease && (
              <Button
                size="sm"
                variant={step.canPass ? "outline" : "default"}
                focusableWhenDisabled
                disabled={disabled}
                onClick={() => send(() => releaseTask(projectId, taskId), "Marked released.")}
              >
                <RocketIcon data-icon="inline-start" />
                Mark released
              </Button>
            )}
            <Button size="sm" variant="outline" focusableWhenDisabled disabled={disabled} onClick={fail}>
              <Undo2Icon data-icon="inline-start" />
              QA fail
            </Button>
          </div>
        </>
      )}
    </section>
  );
}
