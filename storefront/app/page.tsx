import { FactoryIcon, LogInIcon } from "lucide-react";
import type { ComponentProps, CSSProperties } from "react";

import { Button } from "@/components/ui/button";
import { getMe } from "@/lib/auth";

// The real pipeline (docs/pipeline). `who` says where each stage runs.
const STAGES = [
  { step: "Intake", who: "GitHub issues and the board" },
  { step: "Triage", who: "The factory" },
  { step: "Refine", who: "An agent on your machine" },
  { step: "Rank", who: "The factory" },
  { step: "Code", who: "An agent on your machine" },
  { step: "Quality", who: "Your CI" },
  { step: "Merge", who: "You", you: true },
  // after merge (board.md ADR-B09/B10): merged isn't released
  { step: "Staging", who: "Your CD, tracked by GitHub deployments" },
  { step: "QA", who: "You", you: true },
  { step: "Release", who: "Your CD; the issue closes here" },
];

const FACTS = [
  {
    title: "You pick the repositories",
    body: "Install the GitHub App on the repos you choose. Oido sees nothing else.",
  },
  {
    title: "Agents run on your machines",
    body: "The factory hands out work and records it. It never holds your git credentials.",
  },
  {
    title: "A person merges",
    body: "Every change is a pull request. Every move is audited.",
  },
];

function SignIn({ size = "default" }: { size?: ComponentProps<typeof Button>["size"] }) {
  return (
    <Button size={size} render={<a href="/api/auth/github?next=/factory" />} nativeButton={false}>
      <LogInIcon data-icon="inline-start" />
      Sign in with GitHub
    </Button>
  );
}

export default async function Home() {
  const me = await getMe();

  return (
    <div className="mx-auto flex min-h-svh max-w-6xl flex-col px-5 sm:px-8">
      <header className="flex h-16 items-center justify-between border-b">
        <a
          href="/"
          className="rounded-sm text-[17px] font-semibold tracking-tight outline-none focus-visible:ring-3 focus-visible:ring-ring/50"
        >
          Oido Software Factory
        </a>
        <div className="flex items-center gap-2">
          <Button variant="ghost" render={<a href="/docs" />} nativeButton={false}>
            Docs
          </Button>
          {me ? (
            <Button variant="outline" render={<a href="/factory" />} nativeButton={false}>
              Factory
            </Button>
          ) : (
            <SignIn />
          )}
        </div>
      </header>

      <main className="flex-1">
        <section className="grid items-center gap-8 py-16 md:grid-cols-[1fr_1.1fr] md:gap-16 md:py-24">
          <div className="max-w-md">
            <h1 className="text-4xl font-semibold leading-[1.15] tracking-tight text-balance">
              Tickets in. Pull requests out. You merge.
            </h1>
            <p className="mt-5 text-lg leading-7 text-muted-foreground">
              One place where your tickets, the coding agents working them and the
              developers driving those agents meet.
            </p>
            <div className="mt-8">
              {me ? (
                <Button size="lg" render={<a href="/factory" />} nativeButton={false}>
                  <FactoryIcon data-icon="inline-start" />
                  Open factory
                </Button>
              ) : (
                <>
                  <SignIn size="lg" />
                  <p className="mt-3 text-[13px] text-muted-foreground">
                    No password. Your GitHub account is the login.
                  </p>
                </>
              )}
            </div>
          </div>

          <figure
            aria-label="Pipeline"
            className="rounded-md p-5 text-[color:var(--ink-muted)] sm:p-6"
            style={{ background: "var(--ink-surface)" }}
          >
            <ol>
              {STAGES.map(({ step, who, you }, i) => (
                <li
                  key={step}
                  className="run-step grid grid-cols-[6rem_1fr] gap-x-3 border-b border-white/10 py-3.5 last:border-0"
                  style={{ "--step": i } as CSSProperties}
                >
                  <span className="font-medium text-[#fdfdfc]">{step}</span>
                  <span className={`text-sm ${you ? "font-medium text-[#fdfdfc]" : ""}`}>{who}</span>
                </li>
              ))}
            </ol>
          </figure>
        </section>

        <section aria-label="How access works" className="grid gap-8 border-t py-12 sm:grid-cols-3">
          {FACTS.map(({ title, body }) => (
            <div key={title}>
              <h2 className="text-base font-semibold">{title}</h2>
              <p className="mt-2 text-sm leading-6 text-muted-foreground">{body}</p>
            </div>
          ))}
        </section>
      </main>

      <footer className="flex h-16 items-center border-t text-[13px] text-muted-foreground">
        Oido Software Factory, early access
      </footer>
    </div>
  );
}
