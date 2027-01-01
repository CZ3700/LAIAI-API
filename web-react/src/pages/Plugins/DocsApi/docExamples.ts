export function headingId(text: string) {
  return text.trim().toLowerCase().replace(/[^\p{Letter}\p{Number}\p{Mark}_\s-]/gu, '').replace(/\s+/g, '-');
}

// Use the same rendered text for the outline and its targets. In particular,
// underscores in API names are meaningful and titles may occur more than once.
export function buildOutline(headings: Pick<HTMLElement, 'tagName' | 'textContent'>[]) {
  const assigned = new Set<string>();
  return headings.map(heading => {
    const text = heading.textContent?.trim() ?? '';
    const base = headingId(text) || 'section';
    let anchor = base;
    for (let n = 2; assigned.has(anchor); n++) anchor = base + '-' + n;
    assigned.add(anchor);
    return { text, level: heading.tagName === 'H2' ? 2 : 3, anchor };
  });
}

export function hasMarkdownTitle(markdown: string) {
  for (const unit of markdownUnits(markdown)) {
    if (/^ {0,3}#\s+/.test(unit)) return true;
  }
  return false;
}

// Keep each Markdown fence together. Container and tab markers in examples are data.
function* markdownUnits(markdown: string) {
  const lines = markdown.split(/\r\n?|\n/);
  let inList = false;
  for (let i = 0; i < lines.length; i++) {
    const start = /^( {0,3})(`{3,}|~{3,})/.exec(lines[i]);
    if (!start) {
      if (/^ {0,3}(?:[-+*]|\d+[.)])\s+/.test(lines[i])) inList = true;
      else if (/^\S/.test(lines[i])) inList = false;
      yield lines[i];
      continue;
    }

    const [, indent, fence] = start;
    const end = new RegExp('^ {0,3}' + fence[0] + '{' + fence.length + ',}\\s*$');
    const first = i;
    while (++i < lines.length && !end.test(lines[i])) { /* scan to the matching fence */ }
    const block = lines.slice(first, i + 1);
    // Some older articles indent only the opening fence of a list item.
    // Restore the container margin, preserving whitespace inside the example.
    // This affects rendering only. Copy Markdown still uses the authored source.
    if (inList && indent && i < lines.length && /^\S/.test(lines[i]) && block.slice(1, -1).some(line => /^\S/.test(line))) {
      for (let j = 1; j < block.length; j++) block[j] = indent + block[j];
    }
    yield block.join('\n');
  }
}

export function parseMarkdownBlocks(markdown: string) {
  const sections: { type: string; content: string }[] = [];
  let type = 'markdown';
  let content: string[] = [];
  function flush() {
    if (content.length) sections.push({ type, content: content.join('\n') });
    content = [];
  }
  for (const unit of markdownUnits(markdown)) {
    const marker = /^:::\s*(cards|steps|tabs)?\s*$/.exec(unit.trim());
    if (marker && (type === 'markdown' ? marker[1] : !marker[1])) {
      flush();
      type = marker[1] || 'markdown';
    } else {
      content.push(unit);
    }
  }
  flush();
  return sections;
}

export function parseTabs(content: string) {
  const tabs: { title: string; content: string }[] = [];
  let current: { title: string; content: string } | undefined;
  for (const unit of markdownUnits(content)) {
    const header = /^[ \t]*===[ \t]*(.+)$/.exec(unit);
    if (header) {
      current = { title: header[1].trim(), content: '' };
      tabs.push(current);
    } else if (current) {
      current.content += unit + '\n';
    }
  }
  return tabs.map(tab => ({ ...tab, content: tab.content.trim() }));
}
