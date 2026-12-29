type OutlineNode<T> = {
  id: number;
  title: string;
  slug?: string;
  default_expanded?: boolean;
  children: T[];
};

// Expand the path to a search hit without changing the reader's normal view.
export function docOutline<T extends OutlineNode<T>>(nodes: T[], search: string) {
  const query = search.trim().toLowerCase();
  const open: string[] = [];
  function visit(list: T[]): T[] {
    const result: T[] = [];
    for (const node of list) {
      const children = visit(node.children ?? []);
      if (children.length && (query || node.default_expanded)) open.push(String(node.id));
      if (!query) result.push(node);
      else if (children.length || node.title.toLowerCase().includes(query) || node.slug?.toLowerCase().includes(query)) {
        result.push({ ...node, children });
      }
    }
    return result;
  }
  return { tree: visit(nodes), open };
}
