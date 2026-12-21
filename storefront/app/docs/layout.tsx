import { cookies } from "next/headers";
import Link from "next/link";

import { DocsNav, DocsPager } from "@/components/docs/docs-nav";
import { Button } from "@/components/ui/button";
import {
  Sidebar,
  SidebarContent,
  SidebarHeader,
  SidebarInset,
  SidebarProvider,
  SidebarTrigger,
} from "@/components/ui/sidebar";
import { getMe } from "@/lib/auth";

import "./docs.css";

export const metadata = {
  title: { default: "Docs | Oido Software Factory", template: "%s | Oido docs" },
};

// Public docs: readable signed in or not.
export default async function DocsLayout({ children }: LayoutProps<"/docs">) {
  const [me, jar] = await Promise.all([getMe(), cookies()]);
  return (
    <SidebarProvider defaultOpen={jar.get("sidebar_state")?.value !== "false"}>
      <Sidebar>
        <SidebarHeader className="h-16 justify-center border-b px-4">
          <Link href="/docs" className="text-sm font-semibold">
            Documentation
          </Link>
        </SidebarHeader>
        <SidebarContent>
          <DocsNav />
        </SidebarContent>
      </Sidebar>
      <SidebarInset>
        <header className="sticky top-0 z-10 flex h-16 shrink-0 items-center justify-between gap-4 border-b bg-background px-4 sm:px-6">
          <div className="flex items-center gap-2">
            <SidebarTrigger aria-label="Toggle docs navigation" />
            <a href="/" className="rounded-sm text-[17px] font-semibold tracking-tight outline-none focus-visible:ring-3 focus-visible:ring-ring/50">
              Oido Software Factory
            </a>
          </div>
          <Button variant="outline" render={<a href={me ? "/factory" : "/api/auth/github?next=/factory"} />} nativeButton={false}>
            {me ? "Open factory" : "Sign in with GitHub"}
          </Button>
        </header>
        <main className="px-4 py-10 sm:px-8">
          <article className="docs-prose mx-auto max-w-3xl">
            {children}
            <DocsPager />
          </article>
        </main>
      </SidebarInset>
    </SidebarProvider>
  );
}
