// These are article slugs in v1compat/default_docs. ID hints only refine the
// reading list after the catalog has supplied the modality, never the request.
export const mediaGuides: Record<'images' | 'video', Record<string, RegExp>> = {
  images: {
    'gpt-image': /^gpt-image\b/i,
    'google-image': /^gemini\b/i,
    'volc-image': /^(doubao-)?seedream\b/i,
    'wan-image': /^qwen-image\b/i,
    'kling-image': /^kling\b/i,
  },
  video: {
    'volc-video': /^(doubao-)?seedance\b/i,
    'wan-video': /^(happy)?wan(?=\b|\d)/i,
    'kling-video': /^kling\b/i,
    'vidu-video': /^vidu(q?\d|\b)/i,
    'minimax-video': /^minimax\b/i,
  },
};

export function mediaArticles(section: keyof typeof mediaGuides, model: string) {
  const id = model.split('/').at(-1) ?? model;
  const family = Object.entries(mediaGuides[section]).find(([, pattern]) => pattern.test(id));
  return family ? [family[0], section, 'endpoints'] : [section, 'endpoints'];
}
