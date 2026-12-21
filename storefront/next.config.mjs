import createMDX from "@next/mdx";

// Docs pages under app/docs are .mdx (Turbopack: plugins by name, docs/app/guides/mdx.md).
const withMDX = createMDX({
  options: {
    remarkPlugins: ["remark-gfm"],
    rehypePlugins: ["rehype-slug"],
  },
});

export default withMDX({
  output: "standalone",
  pageExtensions: ["ts", "tsx", "js", "jsx", "mdx"],
  // next dev blocks dev assets/HMR from non-localhost hosts; allow the Traefik domain
  allowedDevOrigins: process.env.DOMAIN ? [process.env.DOMAIN] : [],
});
