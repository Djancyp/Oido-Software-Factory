import assert from "node:assert/strict";
import { test } from "node:test";

import { createElement, Fragment } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import { markdown } from "./markdown.ts";

const html = (s: string) => renderToStaticMarkup(createElement(Fragment, null, markdown(s)));

test("markdown renders", () => {
  assert.equal(html("**bold** `x`"), "<p><strong>bold</strong> <code>x</code></p>");
  assert.match(html("[a](https://example.com)"), /href="https:\/\/example.com" target="_blank" rel="noreferrer noopener nofollow"/);
});

test("raw HTML, scripts and unsafe URLs are dropped", () => {
  assert.doesNotMatch(html('<script>alert(1)</script>\n\nhi <img src=x onerror="alert(1)">'), /<script|<img/); // shown as escaped text, never as tags
  assert.doesNotMatch(html("[a](javascript:alert(1)) [b](data:text/html,x) [c](/api/factory)"), /href/);
  assert.doesNotMatch(html("![pixel](https://example.com/p.png)"), /<img/);
});
