import { ExternalLinkIcon } from "lucide-react";
import { redirect } from "next/navigation";

import { Button } from "@/components/ui/button";
import { getMe } from "@/lib/auth";

export const metadata = { title: "Profile | Oido Software Factory" };

// Read-only: the profile mirrors GitHub and refreshes on each sign-in.
export default async function ProfilePage() {
  const me = await getMe();
  if (!me) redirect("/");

  return (
    <div className="mx-auto w-full max-w-2xl">
      <h1 className="text-3xl font-semibold tracking-tight">Profile</h1>
      <div className="mt-8 flex items-center gap-4">
        {me.avatar_url && (
          // eslint-disable-next-line @next/next/no-img-element
          <img src={me.avatar_url} alt="" className="size-16 rounded-full border" />
        )}
        <div className="min-w-0">
          <p className="truncate text-lg font-medium">{me.name || me.github_login}</p>
          <p className="truncate text-sm text-muted-foreground">@{me.github_login}</p>
          {me.email && <p className="truncate text-sm text-muted-foreground">{me.email}</p>}
        </div>
      </div>
      <p className="mt-6 text-sm text-muted-foreground">
        Your name, avatar and email come from GitHub and update each time you sign in.
      </p>
      <Button
        variant="outline"
        className="mt-3"
        render={<a href={`https://github.com/${encodeURIComponent(me.github_login)}`} target="_blank" rel="noreferrer" />}
        nativeButton={false}
      >
        View on GitHub
        <ExternalLinkIcon data-icon="inline-end" />
      </Button>
    </div>
  );
}
