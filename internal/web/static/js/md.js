// Safe markdown subset: HTML is escaped first, then a few constructs are
// re-enabled. Links only for http(s). No raw HTML ever reaches the page.

const esc = (s) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");

function inline(s) {
  const codes = [];
  s = s.replace(/`([^`\n]+)`/g, (_, c) => { codes.push(c); return `\u0000${codes.length - 1}\u0000`; });
  s = s.replace(/\*\*([^*\n]+)\*\*/g, "<strong>$1</strong>");
  s = s.replace(/(^|[^*])\*([^*\n]+)\*/g, "$1<em>$2</em>");
  s = s.replace(/\[([^\]\n]+)\]\((https?:\/\/[^\s)]+)\)/g, '<a href="$2" target="_blank" rel="noopener noreferrer">$1</a>');
  return s.replace(/\u0000(\d+)\u0000/g, (_, i) => `<code>${codes[Number(i)]}</code>`);
}

/** markdown returns sanitized HTML for text. */
export function markdown(text) {
  const src = esc(String(text || "").replace(/\r\n/g, "\n"));
  const out = [];
  const blocks = src.split(/```/);
  blocks.forEach((block, i) => {
    if (i % 2 === 1) {
      out.push(`<pre><code>${block.replace(/^[a-zA-Z0-9_-]*\n/, "")}</code></pre>`);
      return;
    }
    let list = null;
    const flush = () => { if (list) { out.push(`<${list.tag}>${list.items.map((x) => `<li>${inline(x)}</li>`).join("")}</${list.tag}>`); list = null; } };
    let para = [];
    const flushPara = () => { if (para.length) { out.push(`<p>${inline(para.join("<br>"))}</p>`); para = []; } };
    for (const line of block.split("\n")) {
      const ul = line.match(/^\s*[-*]\s+(.*)$/);
      const ol = line.match(/^\s*\d+[.)]\s+(.*)$/);
      const hd = line.match(/^#{1,6}\s+(.*)$/);
      if (ul || ol) {
        flushPara();
        const tag = ul ? "ul" : "ol";
        if (!list || list.tag !== tag) { flush(); list = { tag, items: [] }; }
        list.items.push((ul || ol)[1]);
      } else if (hd) {
        flushPara(); flush();
        out.push(`<p><strong>${inline(hd[1])}</strong></p>`);
      } else if (line.trim() === "") {
        flushPara(); flush();
      } else {
        flush();
        para.push(line);
      }
    }
    flushPara(); flush();
  });
  return out.join("");
}
