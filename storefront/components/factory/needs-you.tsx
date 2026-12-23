import Link from "next/link";

import { attentionKinds, type ProjectStats } from "@/components/factory/project-stats";
import { Accordion, AccordionContent, AccordionItem, AccordionTrigger } from "@/components/ui/accordion";

// What waits on a person, across every project: one entry per kind with a
// total, opening to the projects behind it. Each links to the project page,
// whose queue lists held tasks with their reasons.
export function NeedsYou({ projects }: { projects: ProjectStats[] }) {
  const kinds = attentionKinds(projects);

  if (kinds.length === 0) {
    return <p className="text-sm text-muted-foreground">Nothing needs you right now.</p>;
  }
  return (
    <section aria-labelledby="needs-you">
      <h2 id="needs-you" className="mb-1 text-sm font-medium">
        Needs you
      </h2>
      <Accordion multiple className="rounded-lg border">
        {kinds.map((k) => (
          <AccordionItem key={k.field} value={k.field} className="px-3">
            <AccordionTrigger className="tabular-nums">{k.label(k.total)}</AccordionTrigger>
            <AccordionContent>
              <ul className="flex flex-col gap-1">
                {k.from.map((p) => (
                  <li key={p.id} className="flex items-baseline justify-between gap-4">
                    <Link href={`/factory/projects/${p.id}`} className="min-w-0 break-words">
                      {p.name}
                    </Link>
                    <span className="shrink-0 text-muted-foreground tabular-nums">{k.label(p[k.field])}</span>
                  </li>
                ))}
              </ul>
            </AccordionContent>
          </AccordionItem>
        ))}
      </Accordion>
    </section>
  );
}
