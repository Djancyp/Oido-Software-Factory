"use client";

import { usePathname, useRouter } from "next/navigation";

import { ACTORS, AREAS, ORDERS, activityQuery, type ActivityFilters } from "@/components/factory/activity/model";
import { Button } from "@/components/ui/button";
import { Field, FieldLabel } from "@/components/ui/field";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import type { Member } from "@/lib/types";

// The activity page's filters live in the URL: a change replaces the search
// params, the server re-renders the first page, and the view can be shared.
export function ActivityFilterBar({ filters, members }: { filters: ActivityFilters; members: Member[] }) {
  const router = useRouter();
  const pathname = usePathname();
  const set = (patch: ActivityFilters) => {
    const q = activityQuery({ ...filters, ...patch });
    router.replace(q ? `${pathname}?${q}` : pathname);
  };
  const options = (m: Record<string, string>) =>
    Object.entries(m).map(([v, label]) => (
      <NativeSelectOption key={v} value={v}>
        {label}
      </NativeSelectOption>
    ));
  const active = Boolean(activityQuery(filters));

  return (
    <div className="flex flex-wrap items-end gap-3">
      <Field className="w-auto">
        <FieldLabel htmlFor="activity-area">Area</FieldLabel>
        <NativeSelect id="activity-area" value={filters.area ?? ""} onChange={(e) => set({ area: e.target.value })}>
          {options(AREAS)}
        </NativeSelect>
      </Field>
      <Field className="w-auto">
        <FieldLabel htmlFor="activity-actor">Done by</FieldLabel>
        <NativeSelect id="activity-actor" value={filters.actor ?? ""} onChange={(e) => set({ actor: e.target.value })}>
          {options(ACTORS)}
        </NativeSelect>
      </Field>
      <Field className="w-auto">
        <FieldLabel htmlFor="activity-user">Person</FieldLabel>
        <NativeSelect id="activity-user" value={filters.user ?? ""} onChange={(e) => set({ user: e.target.value })}>
          <NativeSelectOption value="">Anyone</NativeSelectOption>
          {members.map((m) => (
            <NativeSelectOption key={m.id} value={m.id}>
              {m.name || m.login}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      </Field>
      <Field className="w-auto">
        <FieldLabel htmlFor="activity-order">Sort</FieldLabel>
        <NativeSelect id="activity-order" value={filters.order === "asc" ? "asc" : "desc"} onChange={(e) => set({ order: e.target.value })}>
          {options(ORDERS)}
        </NativeSelect>
      </Field>
      {active && (
        <Button variant="ghost" onClick={() => router.replace(pathname)}>
          Clear filters
        </Button>
      )}
    </div>
  );
}
