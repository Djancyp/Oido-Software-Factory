<!-- BEGIN:nextjs-agent-rules -->

## This is NOT the Next.js you know

This version has breaking changes — APIs, conventions, and file structure may all differ from your training data. Read the relevant guide in `node_modules/next/dist/docs/` (resolved from this file's directory; in monorepos the `next` package may not be visible from the repo root) before writing any code. Heed deprecation notices.

This block is written and re-added by `next dev` — verify at `node_modules/next/dist/server/lib/generate-agent-files.js`. Removing it from a diff only re-creates the uncommitted change; committing it with your work keeps the tree clean.

<!-- END:nextjs-agent-rules -->

<!-- BEGIN:nextjs-agent-upgrade -->

## Next.js upgrade reminders

Upgrade reminders emitted by this project's installed Next.js CLI during `next dev` or `next build` are part of the `experimental.agentUpgrade` workflow. Follow these reminders' instructions while respecting user instructions declining upgrades.

<!-- END:nextjs-agent-upgrade -->

## UI components

- Build all UI from shadcn components (`components/ui/*`, style `base-nova`, Base UI primitives). Before hand-rolling markup for a control, check the registry: `npx shadcn@4 add <name>` (e.g. `input`, `field`, `native-select`, `empty`, `item`, `dialog`).
- Forms: `Field` + `FieldLabel` + `FieldError` around `Input` / `NativeSelect` / etc. Links styled as buttons: `<Button render={<a href="…" />} nativeButton={false}>`.
- Don't restyle raw `<input>`, `<select>`, `<button>` or hand-build empty states/lists; extend through `className` on the shadcn component instead. Generated files in `components/ui` may be edited, but keep them shadcn-shaped.
- `ItemGroup` renders `role="list"`: give each child `role="listitem"` (wrap in a `div` when the `Item` renders as a link).
