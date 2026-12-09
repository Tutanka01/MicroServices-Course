import { Fragment } from "react";

// A small Markdown renderer for the generated texts: headings, paragraphs, lists, quotes,
// bold, italic, inline code and links. It builds React elements only (no innerHTML),
// so generated content can never inject markup or scripts.

function inline(text, keyPrefix = "i") {
  const out = [];
  const pattern = /(\*\*[^*]+\*\*|__[^_]+__|\*[^*\s][^*]*\*|_[^_\s][^_]*_|`[^`]+`|\[[^\]]+\]\([^)\s]+\))/g;
  let last = 0;
  let match;
  let n = 0;
  while ((match = pattern.exec(text))) {
    if (match.index > last) out.push(text.slice(last, match.index));
    const token = match[0];
    const key = `${keyPrefix}-${n++}`;
    if (token.startsWith("**") || token.startsWith("__")) out.push(<strong key={key}>{token.slice(2, -2)}</strong>);
    else if (token.startsWith("`")) out.push(<code key={key}>{token.slice(1, -1)}</code>);
    else if (token.startsWith("[")) {
      const [, label, href] = token.match(/^\[([^\]]+)\]\(([^)\s]+)\)$/) || [];
      const safe = /^https?:\/\//i.test(href || "");
      out.push(safe ? <a key={key} href={href} target="_blank" rel="noreferrer noopener">{label}</a> : <Fragment key={key}>{label}</Fragment>);
    } else out.push(<em key={key}>{token.slice(1, -1)}</em>);
    last = match.index + token.length;
  }
  if (last < text.length) out.push(text.slice(last));
  return out;
}

export function parseBlocks(source) {
  const lines = String(source || "").replace(/\r\n?/g, "\n").split("\n");
  const blocks = [];
  let paragraph = [];
  let list = null;
  const flushParagraph = () => {
    if (paragraph.length) blocks.push({ type: "p", text: paragraph.join(" ") });
    paragraph = [];
  };
  const flushList = () => {
    if (list) blocks.push(list);
    list = null;
  };
  for (const raw of lines) {
    const line = raw.trimEnd();
    const heading = line.match(/^(#{1,6})\s+(.*)$/);
    const bullet = line.match(/^\s*[-*+]\s+(.*)$/);
    const ordered = line.match(/^\s*\d+[.)]\s+(.*)$/);
    const quote = line.match(/^>\s?(.*)$/);
    if (!line.trim()) {
      flushParagraph();
      flushList();
    } else if (/^(-{3,}|\*{3,}|_{3,})$/.test(line.trim())) {
      flushParagraph();
      flushList();
      blocks.push({ type: "hr" });
    } else if (heading) {
      flushParagraph();
      flushList();
      blocks.push({ type: "h", level: Math.min(heading[1].length + 1, 6), text: heading[2] });
    } else if (bullet || ordered) {
      flushParagraph();
      const type = bullet ? "ul" : "ol";
      if (!list || list.type !== type) {
        flushList();
        list = { type, items: [] };
      }
      list.items.push((bullet || ordered)[1]);
    } else if (quote) {
      flushParagraph();
      flushList();
      blocks.push({ type: "quote", text: quote[1] });
    } else {
      flushList();
      paragraph.push(line.trim());
    }
  }
  flushParagraph();
  flushList();
  return blocks;
}

export default function Markdown({ source, className = "markdown" }) {
  const blocks = parseBlocks(source);
  return (
    <div className={className}>
      {blocks.map((block, i) => {
        const key = `b${i}`;
        if (block.type === "h") {
          const Tag = `h${block.level}`;
          return <Tag key={key}>{inline(block.text, key)}</Tag>;
        }
        if (block.type === "ul" || block.type === "ol") {
          const Tag = block.type;
          return <Tag key={key}>{block.items.map((item, j) => <li key={j}>{inline(item, `${key}-${j}`)}</li>)}</Tag>;
        }
        if (block.type === "quote") return <blockquote key={key}>{inline(block.text, key)}</blockquote>;
        if (block.type === "hr") return <hr key={key} />;
        return <p key={key}>{inline(block.text, key)}</p>;
      })}
    </div>
  );
}
