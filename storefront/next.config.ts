import createMDX from "@next/mdx";
import type { NextConfig } from "next";

// Docs pages under app/docs are .mdx (Turbopack: plugins by name, docs/app/guides/mdx.md).
const withMDX = createMDX({
  options: {
    remarkPlugins: ["remark-gfm"],
    rehypePlugins: ["rehype-slug"],
  },
});

const config: NextConfig = {
  output: "standalone",
  pageExtensions: ["ts", "tsx", "mdx"],
  // next dev blocks dev assets/HMR from non-localhost hosts; allow the Traefik domain
  allowedDevOrigins: process.env.DOMAIN ? [process.env.DOMAIN] : [],
};

export default withMDX(config);
