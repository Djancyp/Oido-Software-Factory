import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";

export const metadata = { title: "Project Board | Oido Software Factory" };

// Placeholder until the Project Board page is built.
export default function Page() {
  return (
    <Empty className="mx-auto w-full max-w-4xl border">
      <EmptyHeader>
        <EmptyTitle>Project Board</EmptyTitle>
        <EmptyDescription>Coming soon.</EmptyDescription>
      </EmptyHeader>
    </Empty>
  );
}
