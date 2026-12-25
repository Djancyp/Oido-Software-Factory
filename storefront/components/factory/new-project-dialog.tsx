"use client";

import { ExternalLinkIcon, PlusIcon } from "lucide-react";
import { useState, useTransition } from "react";

import { createProject } from "@/app/factory/actions";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOptGroup, NativeSelectOption } from "@/components/ui/native-select";
import type { Installation } from "@/lib/auth";

// Two-step onboarding modal: 1) name, 2) optional repository. Closing discards the draft.
// installations: null = no GitHub App on this server.
export function NewProjectDialog({
  installations,
  variant = "outline",
}: {
  installations: Installation[] | null;
  variant?: "default" | "outline";
}) {
  const [open, setOpen] = useState(false);
  const [step, setStep] = useState<1 | 2>(1);
  const [name, setName] = useState("");
  const [repoId, setRepoId] = useState("");
  const [error, setError] = useState("");
  const [pending, startTransition] = useTransition();

  const groups = (installations ?? [])
    .filter((i) => !i.suspended)
    .map((i) => ({ account: i.account_login, repos: i.repos }))
    .filter((g) => g.repos.length > 0);

  function onOpenChange(next: boolean) {
    if (pending) return; // don't drop the dialog mid-submit
    setOpen(next);
    if (!next) {
      setStep(1);
      setName("");
      setRepoId("");
      setError("");
    }
  }

  function next(e: React.FormEvent) {
    e.preventDefault();
    const n = name.trim();
    if (!n) return setError("Give the project a name.");
    if (n.length > 100) return setError("Project names can be at most 100 characters.");
    setError("");
    setStep(2);
  }

  function submit(e: React.FormEvent) {
    e.preventDefault();
    if (pending) return;
    startTransition(async () => {
      // On success the action redirects (navigation unmounts the dialog); it returns only on error.
      const res = await createProject(name, repoId || null);
      if (res?.error) {
        setError(res.error);
        if (res.error.includes("name")) setStep(1);
      }
    });
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogTrigger render={<Button variant={variant} />}>
        <PlusIcon data-icon="inline-start" />
        <span className="group-data-[collapsible=icon]:sr-only">New project</span>
      </DialogTrigger>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{step === 1 ? "Name your project" : "Add a repository"}</DialogTitle>
          <DialogDescription>
            Step {step} of 2 ·{" "}
            {step === 1
              ? "A project groups the repositories Oido works on together."
              : "Optional. You can add or change repositories later."}
          </DialogDescription>
        </DialogHeader>

        {step === 1 ? (
          <form onSubmit={next} className="grid gap-4">
            <Field data-invalid={error ? true : undefined}>
              <FieldLabel htmlFor="project-name">Project name</FieldLabel>
              <Input
                id="project-name"
                autoFocus
                maxLength={100}
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="e.g. Checkout redesign"
                aria-invalid={error ? true : undefined}
                aria-describedby={error ? "project-name-error" : undefined}
              />
              <FieldError id="project-name-error">{error}</FieldError>
            </Field>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
                Cancel
              </Button>
              <Button type="submit">Next</Button>
            </DialogFooter>
          </form>
        ) : (
          <form onSubmit={submit} className="grid gap-4">
            {installations === null ? (
              <p className="text-sm text-muted-foreground">
                Repository access isn&apos;t set up on this server yet (no GitHub App configured). You can
                create the project without one.
              </p>
            ) : groups.length === 0 ? (
              <div className="grid gap-2">
                <p className="text-sm text-muted-foreground">
                  {installations.length === 0
                    ? "Install the GitHub App on the repositories you want Oido to work on."
                    : "No repositories are available. Grant access on GitHub, or reauthorize if an installation is suspended."}
                </p>
                <Button variant="outline" render={<a href="/api/github/install" />} nativeButton={false}>
                  {installations.length === 0 ? "Install the GitHub App" : "Grant repositories on GitHub"}
                  <ExternalLinkIcon data-icon="inline-end" />
                </Button>
              </div>
            ) : (
              <Field data-invalid={error ? true : undefined}>
                <FieldLabel htmlFor="project-repo">Repository</FieldLabel>
                <NativeSelect
                  id="project-repo"
                  value={repoId}
                  onChange={(e) => setRepoId(e.target.value)}
                  className="w-full"
                >
                  <NativeSelectOption value="">No repository</NativeSelectOption>
                  {groups.map((g) => (
                    <NativeSelectOptGroup key={g.account} label={g.account}>
                      {g.repos.map((r) => (
                        <NativeSelectOption key={r.id} value={r.id}>
                          {r.full_name}
                          {r.private ? " (private)" : ""}
                        </NativeSelectOption>
                      ))}
                    </NativeSelectOptGroup>
                  ))}
                </NativeSelect>
                <FieldDescription>Only repositories you granted Oido are listed.</FieldDescription>
              </Field>
            )}
            {error && <FieldError>{error}</FieldError>}
            <DialogFooter>
              <Button type="button" variant="outline" disabled={pending} onClick={() => setStep(1)}>
                Back
              </Button>
              <Button type="submit" disabled={pending}>
                {pending ? "Creating…" : "Create project"}
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  );
}
