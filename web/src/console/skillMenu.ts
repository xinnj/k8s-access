/** The query after a leading "/" when the text has no whitespace; null otherwise. */
export function slashQuery(text: string): string | null {
  if (!text.startsWith('/')) return null;
  const rest = text.slice(1);
  if (/\s/.test(rest)) return null;
  return rest;
}

/** Skills whose name or description contains the query, case-insensitive. */
export function filterSkills<T extends { name: string; description: string }>(
  skills: T[],
  query: string,
): T[] {
  const needle = query.trim().toLowerCase();
  if (needle === '') return skills;
  return skills.filter(
    (skill) =>
      skill.name.toLowerCase().includes(needle) ||
      skill.description.toLowerCase().includes(needle),
  );
}

/** Moves a menu highlight with wrap-around; an empty list stays at 0. */
export function stepHighlight(current: number, delta: 1 | -1, count: number): number {
  if (count <= 0) return 0;
  return (current + delta + count) % count;
}
