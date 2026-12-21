# ADR: Storefront to TypeScript (incremental)

Status: **Built** (2026-12-21). The storefront is all TypeScript: no `.js`/`.jsx`/`.mjs` source is left, and `allowJs` is gone.

## Context

The storefront (Next 16, App Router) is ~9.5k lines of JS/JSX. Every call to the auth gateway and the factory goes through `lib/auth`, and response shapes are unchecked: a field rename in a Go handler breaks the UI silently, and only at runtime. Neither Go service publishes an OpenAPI spec, so there is nothing to generate client types from.

Feature branches touch storefront files constantly, so a change that renames every file at once would conflict with all in-flight work.

## Decision

Convert incrementally with `strict` on from day one and `allowJs` as the bridge.

- `tsconfig.json` replaces `jsconfig.json` (same `@/*` alias). `allowJs: true` keeps existing `.js`/`.jsx` building; JS files are not type-checked (`checkJs` off).
- `next.config.mjs` adds `ts`/`tsx` to `pageExtensions`. `components.json` sets `"tsx": true`, so new shadcn components arrive as TSX.
- `npm run typecheck` runs `next typegen && tsc --noEmit`. `next build` also runs `tsc` (TypeScript 7 CLI, Next's default) and fails on type errors.
- Gateway response types (`Me`, `Settings`, `Installation`, `Repo`) are hand-written in `lib/auth.ts`, mirroring `auth-gateway/internal/api`. `factory<T>()` takes the caller's expected shape. It is not validated at runtime; parse with zod (already a dependency) where a wrong shape would cause harm.
- The module keeps its name, `lib/auth`, so no importer changes.

### Order

1. **Done:** tooling and `lib/auth.ts`.
2. **Done:** server actions, and the pure models (`components/factory/{board,activity}/model.ts`). The board payload types (`Board`, `Task`, `Status` and so on) live in `board/model.ts`, the activity types in `activity/model.ts`. The `model.test.ts` tests run under plain Node (`npm test` = `node --test`, native type stripping in Node ≥ 22.18) and import `./model.ts` (`allowImportingTsExtensions`), so the models must stay erasable-only: no `enum`, no `namespace`. Model functions take only the fields they read (`Pick<…>`), so test fixtures stay small.
3. **Done:** `components/factory/*` and `app/*`. Project-level factory types (`Project`, `ProjectRepo`, `Member`, `AgentToken`, `TriageSettings`) live in `lib/types.ts`. Optimistic placeholders (`tmp-` ids) are cast to `Task`/`Status`; they carry only the fields the card needs until `refresh()` brings the real row. Pages and layouts use the generated `PageProps<'/route'>` / `LayoutProps<'/route'>` helpers (from `next typegen`). Task detail, triage, queue, flow, activity and file shapes live next to their models (`board/model.ts`, `activity/model.ts`, `lib/types.ts`).
4. **Done** (pulled forward: TS infers every destructured prop of a JS component as required, so the UI kit had to go first): `components/ui/*` and `hooks/use-mobile` re-added from the shadcn registry as TSX. A comparison with the old JSX showed type-only differences, so no local edits were lost. `mdx-components`, `components/docs` and the rest followed.
5. **Done:** `allowJs` and the `js`/`jsx` page extensions are dropped. `next.config.ts` (typed `NextConfig`), `scripts/omarchy-themes.ts` (run with `node`), and `postcss.config.json`, since Next documents only `.js`/`.mjs`/`.json` for PostCSS.

Convert a folder when no open branch is editing it, to avoid rename conflicts.

## Alternatives considered

- **Rename everything at once.** Clean end state, but it conflicts with every open branch and lands as one huge, mostly-`any` diff.
- **JSDoc + `checkJs`.** No renames, but generics and unions are clumsy to write in JSDoc, and it is a dead end if we want TS later anyway.
- **OpenAPI codegen.** It would give the best drift protection, but neither Go service has a spec, and adding one is its own project.

## Consequences

- **Good:** typed gateway boundary, editor completion, Next's TS plugin checks `'use client'` and segment config, and type errors fail the build.
- **Bad:** the hand-written types can drift from the Go structs. Server payloads are trusted at the `factory<T>()` boundary, with non-null assertions (`data!`) after the status check.
- **Mitigation:**
  - Keep the types next to the fetch helpers so a Go change has one place to mirror.
  - If drift causes a real bug, generate the types from Go structs (e.g. `tygo`) rather than adding a spec.
