import { LogoutButton } from "@/components/logout-button";
import { SidebarTrigger } from "@/components/ui/sidebar";

export function AppHeader({ me }) {
  return (
    <header className="sticky top-0 z-10 flex h-16 shrink-0 items-center justify-between gap-4 border-b bg-background px-4 sm:px-6">
      <div className="flex items-center gap-2">
        <SidebarTrigger aria-label="Toggle projects" />
        <a
          href="/factory"
          className="rounded-sm text-[17px] font-semibold tracking-tight outline-none focus-visible:ring-3 focus-visible:ring-ring/50"
        >
          Oido Software Factory
        </a>
      </div>
      <div className="flex items-center gap-3">
        {me.avatar_url && (
          // eslint-disable-next-line @next/next/no-img-element
          <img src={me.avatar_url} alt="" className="size-7 rounded-full border" />
        )}
        <span className="hidden text-sm sm:inline">
          {me.name || me.github_login} <span className="text-muted-foreground">@{me.github_login}</span>
        </span>
        <LogoutButton />
      </div>
    </header>
  );
}
