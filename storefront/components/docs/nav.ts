// Docs table of contents: one source for the sidebar and prev/next links.
export const DOCS_NAV = [
  {
    title: "Start here",
    pages: [
      { slug: "", title: "Introduction" },
      { slug: "quickstart", title: "Quickstart" },
      { slug: "concepts", title: "Core concepts" },
    ],
  },
  {
    title: "Using the factory",
    pages: [
      { slug: "projects", title: "Projects & repositories" },
      { slug: "board", title: "Project board" },
      { slug: "github-sync", title: "GitHub issue sync" },
      { slug: "triage", title: "Ticket triage" },
      { slug: "pipeline", title: "The pipeline" },
      { slug: "agent-queue", title: "Agent queue" },
      { slug: "quality", title: "Quality & review" },
      { slug: "dashboard", title: "Dashboard & audit" },
      { slug: "teams", title: "Teams & members" },
    ],
  },
  {
    title: "Agents",
    pages: [
      { slug: "agents", title: "Running an agent" },
      { slug: "osf-cli", title: "osf CLI reference" },
      { slug: "mcp", title: "MCP server" },
    ],
  },
  {
    title: "Self-hosting",
    pages: [
      { slug: "self-hosting", title: "Run the stack" },
      { slug: "github-app", title: "GitHub App setup" },
      { slug: "configuration", title: "Configuration" },
      { slug: "operations", title: "Operations" },
    ],
  },
  {
    title: "Reference",
    pages: [
      { slug: "architecture", title: "Architecture" },
      { slug: "security", title: "Security model" },
      { slug: "api", title: "HTTP API" },
      { slug: "troubleshooting", title: "Troubleshooting" },
    ],
  },
];

export const href = (slug: string) => (slug ? `/docs/${slug}` : "/docs");
export const FLAT = DOCS_NAV.flatMap((s) => s.pages);
