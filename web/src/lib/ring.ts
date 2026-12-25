// The geometry of the ring: a segment for each of n things, the first one
// centred at the top, going round clockwise. Apart from React so it can be
// tested on its own.

/** ringMax is how many Apps fit around the launcher's ring. */
export const ringMax = 12;

/** pointOn is the point at degrees, clockwise from the top, of a circle around (centre, centre). */
export function pointOn(centre: number, radius: number, degrees: number): { x: number; y: number } {
  const a = ((degrees - 90) * Math.PI) / 180;
  const round = (n: number) => Math.round(n * 100) / 100;
  return { x: round(centre + radius * Math.cos(a)), y: round(centre + radius * Math.sin(a)) };
}

/** angleOf is where the middle of segment i of n is. */
export function angleOf(i: number, n: number): number {
  return (i * 360) / n;
}

/**
 * segmentPath is segment i of n as an SVG path, with gap degrees between it
 * and the next. Round line ends reach into the gap: leave room for them.
 */
export function segmentPath(centre: number, radius: number, i: number, n: number, gap: number): string {
  const sweep = 360 / n - gap;
  const middle = angleOf(i, n);
  const from = pointOn(centre, radius, middle - sweep / 2);
  const to = pointOn(centre, radius, middle + sweep / 2);
  return `M${from.x} ${from.y}A${radius} ${radius} 0 ${sweep > 180 ? 1 : 0} 1 ${to.x} ${to.y}`;
}
