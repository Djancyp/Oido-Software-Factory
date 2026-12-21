"use client";

import { LogOutIcon, UserPlusIcon, UserMinusIcon } from "lucide-react";
import { useState, useTransition } from "react";

import { addMember, removeMember } from "@/app/factory/projects/[id]/board/actions";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import type { ActionResult, Member } from "@/lib/types";
import { Item, ItemActions, ItemContent, ItemDescription, ItemGroup, ItemMedia, ItemTitle } from "@/components/ui/item";

// Project members (docs/architecture/pipeline.md). The owner adds people by
// GitHub login and removes them; a member can leave. Removing someone revokes
// their agent tokens.
export function ProjectMembers({ projectId, members, me }: { projectId: string; members: Member[]; me: string }) {
  const [pending, start] = useTransition();
  const [error, setError] = useState<string | null>(null);
  const isOwner = members.some((m) => m.owner && m.id === me);
  const run = (fn: () => Promise<ActionResult>) =>
    start(async () => {
      setError(null);
      const res = await fn();
      if (res?.error) setError(res.error);
    });

  return (
    <FieldGroup>
      {isOwner && (
        <form
          onSubmit={(e) => {
            e.preventDefault();
            const form = e.currentTarget;
            const login = String(new FormData(form).get("login") ?? "").trim();
            if (!login) return;
            run(async () => {
              const res = await addMember(projectId, login);
              if (!res.error) form.reset();
              return res;
            });
          }}
        >
          <Field data-invalid={error ? true : undefined}>
            <FieldLabel htmlFor="member-login">Add a member</FieldLabel>
            <div className="flex gap-2">
              <Input id="member-login" name="login" maxLength={40} placeholder="GitHub login" autoComplete="off" />
              <Button type="submit" disabled={pending}>
                <UserPlusIcon data-icon="inline-start" />
                Add
              </Button>
            </div>
            <FieldDescription>
              Members share the board, triage suggestions and the agent queue, and mint their own agent tokens.
              Settings, repositories and the triage key stay with you.
            </FieldDescription>
            <FieldError>{error}</FieldError>
          </Field>
        </form>
      )}
      {!isOwner && error && <FieldError>{error}</FieldError>}

      <ItemGroup aria-label="Members">
        {members.map((m) => {
          const self = m.id === me;
          const canRemove = !m.owner && (isOwner || self);
          return (
            <Item key={m.id} role="listitem" variant="outline" size="sm">
              {m.avatar_url && (
                <ItemMedia>
                  <img src={m.avatar_url} alt="" className="size-8 rounded-full" />
                </ItemMedia>
              )}
              <ItemContent>
                <ItemTitle>
                  {m.name}
                  {m.owner && <Badge variant="secondary">Owner</Badge>}
                  {self && <span className="text-muted-foreground">(you)</span>}
                </ItemTitle>
                {m.login && <ItemDescription>@{m.login}</ItemDescription>}
              </ItemContent>
              {canRemove && (
                <ItemActions>
                  <Button
                    variant="ghost"
                    size="sm"
                    disabled={pending}
                    onClick={() => run(() => removeMember(projectId, m.id))}
                    aria-label={self ? "Leave this project" : `Remove ${m.name}`}
                  >
                    {self ? <LogOutIcon data-icon="inline-start" /> : <UserMinusIcon data-icon="inline-start" />}
                    {self ? "Leave" : "Remove"}
                  </Button>
                </ItemActions>
              )}
            </Item>
          );
        })}
      </ItemGroup>
    </FieldGroup>
  );
}
