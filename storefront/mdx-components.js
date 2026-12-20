import Link from "next/link";

// Required by @next/mdx in the App Router. Internal links use next/link;
// external ones open safely. Prose styling lives in app/docs/docs.css.
function A({ href = "", ...props }) {
  if (href.startsWith("/") || href.startsWith("#")) return <Link href={href} {...props} />;
  return <a href={href} target="_blank" rel="noopener noreferrer" {...props} />;
}

const components = {
  a: A,
  table: (props) => (
    <div className="docs-table">
      <table {...props} />
    </div>
  ),
};

export function useMDXComponents() {
  return components;
}
