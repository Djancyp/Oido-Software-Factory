"use client";

import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { Button } from "@/components/ui/button";

export default function FilesError({ retry }: { error: unknown; retry: () => void }) {
  return (
    <Empty className="mx-auto w-full max-w-5xl border">
      <EmptyHeader>
        <EmptyTitle>Project files couldn&apos;t be loaded</EmptyTitle>
        <EmptyDescription>Try again. If the problem continues, check that file storage is available.</EmptyDescription>
      </EmptyHeader>
      <Button onClick={retry}>Try again</Button>
    </Empty>
  );
}
