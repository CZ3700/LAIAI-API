// Keep the rail tied to authored snippets. No guessed endpoints, auth headers or SDK conversions.
export function headingId(text: string) {
  return text.trim().toLowerCase().replace(/[^\p{Letter}\p{Number}\p{Mark}_\s-]/gu, '').replace(/\s+/g, '-');
}

export function snippetLanguage(language: string, value: string) {
  if (/^(?:\$ )?curl\s/m.test(value)) return 'cURL';
  const names: Record<string, string> = {
    javascript: 'JavaScript', js: 'JavaScript', typescript: 'TypeScript', ts: 'TypeScript',
    python: 'Python', py: 'Python', json: 'JSON', shell: 'Shell', bash: 'Bash', go: 'Go',
    java: 'Java', php: 'PHP', http: 'HTTP', yaml: 'YAML',
  };
  return Object.hasOwn(names, language) ? names[language] : language || 'text';
}

export function docExamples(markdown: string) {
  const examples: { code: string; language: string; source: string; heading: string; line: number }[] = [];
  // Tabs, cards and steps own their internal navigation. Keep their content in place.
  if (/^\s*:::/m.test(markdown)) return examples;
  const lines = markdown.replace(/\r\n?/g, '\n').split('\n');
  let heading = '';
  for (let i = 0; i < lines.length; i++) {
    const title = /^#{2,4}\s+(.+)/.exec(lines[i]);
    if (title) heading = title[1].replace(/\[([^\]]+)\]\([^)]+\)/g, '$1').replace(/[`*_~]/g, '').trim();
    const start = /^ {0,3}(`{3,}|~{3,})\s*([^\s]*)/.exec(lines[i]);
    if (!start) continue;
    const end = new RegExp('^ {0,3}' + start[1][0] + '{' + start[1].length + ',}\\s*$');
    const first = i;
    while (++i < lines.length && !end.test(lines[i])) { /* preserve the entire fence */ }
    if (i === lines.length || !start[2]) continue;
    const code = lines.slice(first + 1, i).join('\n');
    if (!code.trim()) continue;
    examples.push({
      code, language: snippetLanguage(start[2].toLowerCase(), code),
      source: lines.slice(first, i + 1).join('\n'), heading, line: first + 1,
    });
  }
  return examples;
}
