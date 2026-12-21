import { CheckIcon, GitPullRequestArrowIcon, FactoryIcon, LogInIcon } from "lucide-react";
import type { ComponentProps, CSSProperties } from "react";

import { Button } from "@/components/ui/button";
import { getMe } from "@/lib/auth";

// Placeholder run shown in the hero. Real runs replace this once the factory ships.
const RUN = [
  { step: "Read issue", detail: "#412 Rate-limit the public search endpoint" },
  { step: "Cut branch", detail: "oido/412-rate-limit-search", code: true },
  { step: "Run tests", detail: "214 passed, 0 failed", code: true },
  { step: "Open pull request", detail: "#418 ready for your review" },
];

const FACTS = [
  {
    title: "You pick the repositories",
    body: "Install the GitHub App on the repos you choose. Oido sees nothing else.",
  },
  {
    title: "Every change is a pull request",
    body: "Work lands on its own branch. You review it and decide what merges.",
  },
  {
    title: "Access ends when you say so",
    body: "Uninstall the app on GitHub, or sign out here, and Oido stops.",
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
              Describe the change. Review the pull request.
            </h1>
            <p className="mt-5 text-lg leading-7 text-muted-foreground">
              Oido reads the issue, works on a branch in your repository, runs your tests,
              and opens a pull request. Nothing merges without you.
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
            className="rounded-md p-5 text-[color:var(--ink-muted)] sm:p-6"
            style={{ background: "var(--ink-surface)" }}
          >
            <figcaption className="flex items-baseline justify-between gap-4 border-b border-white/15 pb-4 text-sm">
              <span className="font-medium text-[#fdfdfc]">acme/storefront-api</span>
              <span>Example run</span>
            </figcaption>
            <ol className="mt-2">
              {RUN.map(({ step, detail, code }, i) => {
                const last = i === RUN.length - 1;
                return (
                  <li
                    key={step}
                    className="run-step grid grid-cols-[20px_1fr] gap-x-3 gap-y-1 border-b border-white/10 py-4 last:border-0 sm:grid-cols-[20px_9rem_1fr]"
                    style={{ "--step": i } as CSSProperties}
                  >
                    {last ? (
                      <GitPullRequestArrowIcon className="mt-0.5 size-4 text-[#fdfdfc]" aria-hidden />
                    ) : (
                      <CheckIcon className="mt-0.5 size-4" aria-hidden />
                    )}
                    <span className={last ? "font-medium text-[#fdfdfc]" : "text-[#fdfdfc]"}>
                      {step}
                    </span>
                    <span
                      className={`col-start-2 text-sm sm:col-start-3 ${code ? "font-mono text-[13px]" : ""} break-words`}
                    >
                      {detail}
                    </span>
                  </li>
                );
              })}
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
