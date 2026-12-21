"use client";

import { useOptimistic, useState, useTransition } from "react";

import { setTheme } from "@/app/factory/actions";
import { Field, FieldContent, FieldError, FieldLabel, FieldTitle } from "@/components/ui/field";
import { RadioGroup, RadioGroupItem } from "@/components/ui/radio-group";
import themes from "@/lib/themes.json";

// "system" is the stored value for the default (marketing-site) look.
const options = [
  {
    slug: "system",
    name: "Default",
    mode: "light",
    swatches: ["#fdfdfc", "#21201c"],
  },
  ...themes,
];

export function ThemePicker({ current }: { current: string }) {
  const [theme, setOptimistic] = useOptimistic(current);
  const [error, setError] = useState<string | null>(null);
  const [, startTransition] = useTransition();

  const choose = (slug: string) =>
    startTransition(async () => {
      setOptimistic(slug);
      setError((await setTheme(slug)).error);
    });

  return (
    <>
      <RadioGroup
        value={theme}
        onValueChange={choose}
        aria-label="Dashboard theme"
        className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3"
      >
        {options.map((t) => {
          const mode = t.mode === "light" ? "Light" : "Dark";
          return (
            <FieldLabel key={t.slug} htmlFor={`theme-${t.slug}`}>
              <Field orientation="horizontal">
                <FieldContent>
                  <FieldTitle>
                    {t.name}
                    {!t.name.endsWith(mode) && <span className="font-normal text-muted-foreground">{mode}</span>}
                  </FieldTitle>
                  <span aria-hidden className="flex overflow-hidden rounded-sm border">
                    {t.swatches.map((c, i) => (
                      <span key={i} className="h-4 flex-1" style={{ background: c }} />
                    ))}
                  </span>
                </FieldContent>
                <RadioGroupItem value={t.slug} id={`theme-${t.slug}`} />
              </Field>
            </FieldLabel>
          );
        })}
      </RadioGroup>
      {error && <FieldError className="mt-3">{error}</FieldError>}
    </>
  );
}
