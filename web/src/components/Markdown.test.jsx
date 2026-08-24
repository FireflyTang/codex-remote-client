import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { ItemView, MarkdownContent } from "./Timeline.jsx";

describe("Codex Markdown output", () => {
  it("renders agent Markdown as structured HTML including GFM tables", () => {
    const source = [
      "# Result",
      "",
      "A **bold** and *italic* [link](https://example.test) with `inline()`.",
      "",
      "- first",
      "- second",
      "",
      "```js",
      "const answer = 42;",
      "```",
      "",
      "| Name | Value |",
      "| --- | ---: |",
      "| answer | 42 |",
    ].join("\n");
    const html = renderToStaticMarkup(<MarkdownContent>{source}</MarkdownContent>);
    expect(html).toContain("<h1>Result</h1>");
    expect(html).toContain("<strong>bold</strong>");
    expect(html).toContain("<em>italic</em>");
    expect(html).toContain('<a href="https://example.test">link</a>');
    expect(html).toContain("<code>inline()</code>");
    expect(html).toContain("<ul>");
    expect(html).toContain('<code class="language-js">const answer = 42;');
    expect(html).toContain("<table>");
    expect(html).toContain("<th>Name</th>");
  });

  it("does not enable raw HTML", () => {
    const html = renderToStaticMarkup(<MarkdownContent>{"before <script>alert(1)</script> after"}</MarkdownContent>);
    expect(html).not.toContain("<script>");
    expect(html).toContain("&lt;script&gt;alert(1)&lt;/script&gt;");
  });

  it("keeps command output as literal preformatted text", () => {
    const output = "# not a heading\n**not bold**\n<table>literal</table>";
    const html = renderToStaticMarkup(<ItemView item={{ status: "ITEM_STATUS_RUNNING", command: { argv: ["demo"], output } }} />);
    expect(html).toContain("<pre># not a heading\n**not bold**\n&lt;table&gt;literal&lt;/table&gt;</pre>");
    expect(html).not.toContain("<h1>");
    expect(html).not.toContain("<strong>not bold</strong>");
  });
});
