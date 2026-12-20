import { BookOpenIcon } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";

export const metadata = { title: "Project Documentation | Oido Software Factory" };

// Per-project docs aren't built yet; point to the product guide meanwhile.
export default function Page() {
  return (
    <Empty className="mx-auto w-full max-w-4xl border">
      <EmptyHeader>
        <EmptyTitle>Project Documentation</EmptyTitle>
        <EmptyDescription>
          Docs for this project aren&apos;t here yet. The factory guide covers the board, triage, agents and setup.
        </EmptyDescription>
      </EmptyHeader>
      <EmptyContent>
        <Button render={<a href="/docs" />} nativeButton={false}>
          <BookOpenIcon data-icon="inline-start" />
          Open the guide
        </Button>
      </EmptyContent>
    </Empty>
  );
}
