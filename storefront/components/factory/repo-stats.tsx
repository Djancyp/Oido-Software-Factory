import { GitForkIcon, StarIcon } from "lucide-react";

import type { ProjectRepo } from "@/lib/types";

// Colors from github-linguist (languages.yml); unknown → neutral.
const COLORS: Record<string, string> = {
  TypeScript: "#3178c6",
  JavaScript: "#f1e05a",
  Go: "#00ADD8",
  Python: "#3572A5",
  HTML: "#e34c26",
  CSS: "#663399",
  SCSS: "#c6538c",
  Shell: "#89e051",
  Rust: "#dea584",
  Java: "#b07219",
  Kotlin: "#A97BFF",
  Ruby: "#701516",
  PHP: "#4F5D95",
  C: "#555555",
  "C++": "#f34b7d",
  "C#": "#178600",
  Swift: "#F05138",
  Dart: "#00B4AB",
  Vue: "#41b883",
  Svelte: "#ff3e00",
  Lua: "#000080",
  Dockerfile: "#384d54",
  Makefile: "#427819",
  PLpgSQL: "#336790",
  MDX: "#fcb32c",
  Elixir: "#6e4a7e",
  Zig: "#ec915c",
};
const OTHER = "var(--muted-foreground)";
const color = (lang: string) => COLORS[lang] ?? OTHER;

const compact = new Intl.NumberFormat("en", { notation: "compact", maximumFractionDigits: 1 });

// Top 6 languages by bytes, the rest as "Other", like GitHub's sidebar.
function breakdown(languages: ProjectRepo["languages"]) {
  const entries = Object.entries(languages ?? {}).sort((a, b) => b[1] - a[1]);
  const total = entries.reduce((n, [, b]) => n + b, 0);
  if (!total) return [];
  const top = entries.slice(0, 6).map(([name, b]) => ({ name, pct: (b / total) * 100, color: color(name) }));
  const rest = entries.slice(6).reduce((n, [, b]) => n + b, 0);
  if (rest) top.push({ name: "Other", pct: (rest / total) * 100, color: OTHER });
  return top;
}

const pct = (p: number) => (p < 0.1 ? "<0.1" : p.toFixed(1)) + "%";

export function RepoMeta({ repo }: { repo: ProjectRepo }) {
  return (
    <span className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-muted-foreground">
      {repo.language && (
        <span className="inline-flex items-center gap-1.5">
          <span className="size-2.5 rounded-full" style={{ background: color(repo.language) }} aria-hidden />
          {repo.language}
        </span>
      )}
      <span className="inline-flex items-center gap-1" title={`${repo.stargazers_count} stars`}>
        <StarIcon className="size-3.5" aria-hidden />
        <span className="sr-only">Stars:</span>
        {compact.format(repo.stargazers_count)}
      </span>
      <span className="inline-flex items-center gap-1" title={`${repo.forks_count} forks`}>
        <GitForkIcon className="size-3.5" aria-hidden />
        <span className="sr-only">Forks:</span>
        {compact.format(repo.forks_count)}
      </span>
    </span>
  );
}

export function RepoLanguages({ languages }: { languages: ProjectRepo["languages"] }) {
  const langs = breakdown(languages);
  if (!langs.length) return null;
  return (
    <div className="flex w-full flex-col gap-2">
      <div className="flex h-2 w-full gap-0.5 overflow-hidden rounded-full" aria-hidden>
        {langs.map((l) => (
          <span key={l.name} style={{ width: `${l.pct}%`, background: l.color }} className="min-w-0.5" />
        ))}
      </div>
      <ul aria-label="Languages" className="flex flex-wrap gap-x-4 gap-y-1 text-xs">
        {langs.map((l) => (
          <li key={l.name} className="inline-flex items-center gap-1.5">
            <span className="size-2 rounded-full" style={{ background: l.color }} aria-hidden />
            <span className="font-medium">{l.name}</span>
            <span className="text-muted-foreground">{pct(l.pct)}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}
