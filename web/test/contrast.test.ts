import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { describe, expect, it } from 'vitest';

// Contrast is computed from the real token colours and the real opacity and
// tint the stylesheet sets, never eyeballed. If a value in app.css or
// tokens.css drifts, these ratios move with it and the thresholds catch it.

const styles = join(import.meta.dirname, '..', 'src', 'styles');
const tokens = readFileSync(join(styles, 'tokens.css'), 'utf8');
const app = readFileSync(join(styles, 'app.css'), 'utf8');

type Rgb = readonly [number, number, number];

function hex(value: string): Rgb {
  const h = value.replace('#', '');
  return [parseInt(h.slice(0, 2), 16), parseInt(h.slice(2, 4), 16), parseInt(h.slice(4, 6), 16)];
}

// sRGB relative luminance, per WCAG 2.
function luminance([r, g, b]: Rgb): number {
  const channel = (c: number): number => {
    const s = c / 255;
    return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
  };
  return 0.2126 * channel(r) + 0.7152 * channel(g) + 0.0722 * channel(b);
}

function contrast(a: Rgb, b: Rgb): number {
  const la = luminance(a);
  const lb = luminance(b);
  return (Math.max(la, lb) + 0.05) / (Math.min(la, lb) + 0.05);
}

// fg composited over bg at alpha, both opaque, as a translucent layer resolves.
function over([fr, fg, fb]: Rgb, [br, bg, bb]: Rgb, alpha: number): Rgb {
  const mix = (f: number, b: number): number => alpha * f + (1 - alpha) * b;
  return [mix(fr, br), mix(fg, bg), mix(fb, bb)];
}

const roles = ['bg', 'panel', 'panel2', 'muted', 'ok'] as const;
type Theme = Record<(typeof roles)[number], Rgb>;

// The colours each theme declares in tokens.css. The light theme lives inside a
// prefers-color-scheme media block; the dark one is everything before it.
function palette(): { dark: Theme; light: Theme } {
  const split = tokens.indexOf('@media (prefers-color-scheme: light)');
  const read = (text: string): Theme => {
    const found = new Map<string, Rgb>();
    for (const [, name, value] of text.matchAll(/--([a-z0-9-]+):\s*(#[0-9a-fA-F]{6})\b/g)) {
      if (name !== undefined && value !== undefined) {
        found.set(name, hex(value));
      }
    }
    return Object.fromEntries(
      roles.map((role) => {
        const value = found.get(role);
        if (value === undefined) {
          throw new Error(`tokens.css has no --${role}`);
        }
        return [role, value];
      }),
    ) as Theme;
  };
  return { dark: read(tokens.slice(0, split)), light: read(tokens.slice(split)) };
}

const themes = palette();

function staleOpacity(): number {
  const match = app.match(/is-stale[\s\S]*?opacity:\s*([\d.]+)/);
  if (match === null) {
    throw new Error('no stale opacity in app.css');
  }
  return Number(match[1]);
}

function onBadgeTint(): number {
  const match = app.match(/notify\[aria-pressed="true"\]\s*\.notify-state\s*\{[^}]*var\(--ok\)\s*(\d+)%/);
  if (match === null) {
    throw new Error('no On-badge tint in app.css');
  }
  return Number(match[1]) / 100;
}

describe('stale page contrast (item 1)', () => {
  const opacity = staleOpacity();

  it('dims to 0.9', () => {
    expect(opacity).toBe(0.9);
  });

  // The whole dimmed section is one translucent group over the page, so its
  // muted text and its surface composite together: muted body text sits on the
  // page and on panels, where the "too faint" reading was proven (3.38 dark,
  // 3.26 light at the old 0.7).
  it.each(['dark', 'light'] as const)('keeps dimmed muted text readable in the %s theme', (name) => {
    const c = themes[name];
    const text = over(c.muted, c.bg, opacity);
    for (const surface of ['bg', 'panel'] as const) {
      expect(contrast(text, over(c[surface], c.bg, opacity))).toBeGreaterThanOrEqual(4.5);
    }
  });

  it('would fall below 4.5 at the rejected 0.85, so 0.9 is the floor', () => {
    const c = themes.light;
    expect(contrast(over(c.muted, c.bg, 0.85), over(c.bg, c.bg, 0.85))).toBeLessThan(4.5);
  });
});

describe('"On" badge contrast (item 2)', () => {
  const tint = onBadgeTint();

  it('tints the badge at 7%', () => {
    expect(tint).toBe(0.07);
  });

  // The badge text is --ok on an --ok tint over the button: the page behind it
  // at rest, --panel2 on hover. Hover is the worse of the two and must still
  // clear 4.5.
  it.each(['dark', 'light'] as const)('keeps the On label readable in the %s theme, hover included', (name) => {
    const c = themes[name];
    expect(contrast(c.ok, over(c.ok, c.bg, tint))).toBeGreaterThanOrEqual(4.5);
    expect(contrast(c.ok, over(c.ok, c.panel2, tint))).toBeGreaterThanOrEqual(4.5);
  });

  it('would fall below 4.5 on hover at the rejected 10%, so 7% is needed', () => {
    const c = themes.light;
    expect(contrast(c.ok, over(c.ok, c.panel2, 0.1))).toBeLessThan(4.5);
  });
});

describe('colours carry meaning only when they should', () => {
  it('shows the alert count in the text colour, never the waiting accent (item 4)', () => {
    const rule = app.match(/\.alert-count\.has-alerts\s*\{[^}]*\}/)?.[0] ?? '';
    expect(rule).toContain('var(--text)');
    expect(rule).not.toContain('var(--accent)');
  });

  it('gives the On-credits badge the warning colour, as its banner (item 3)', () => {
    const rule = app.match(/\.badge-warn\s*\{[^}]*\}/)?.[0] ?? '';
    expect(rule).toContain('var(--warn)');
  });
});
