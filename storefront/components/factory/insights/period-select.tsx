"use client";

import { usePathname, useRouter } from "next/navigation";

import { DEFAULT_PERIOD, PERIODS } from "@/components/factory/insights/model";
import { Field, FieldLabel } from "@/components/ui/field";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";

// The period lives in the URL, so the page is server-rendered and shareable.
export function PeriodSelect({ days }: { days: number }) {
  const router = useRouter();
  const pathname = usePathname();
  return (
    <Field className="w-auto">
      <FieldLabel htmlFor="insights-period">Period</FieldLabel>
      <NativeSelect
        id="insights-period"
        value={String(days)}
        onChange={(e) => router.replace(e.target.value === String(DEFAULT_PERIOD) ? pathname : `${pathname}?days=${e.target.value}`)}
      >
        {PERIODS.map((d) => (
          <NativeSelectOption key={d} value={String(d)}>
            Last {d} days
          </NativeSelectOption>
        ))}
      </NativeSelect>
    </Field>
  );
}
