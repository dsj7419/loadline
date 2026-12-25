// @vitest-environment jsdom
import { render, screen } from '@testing-library/preact';
import { describe, expect, it } from 'vitest';
import { Gauge } from '../src/components/Gauge';
import './render';

describe('Gauge', () => {
  function renderGauge(value: number, heading: number | null = null) {
    render(<Gauge label="Weekly" ownerId="owner" value={value} reading="—" heading={heading} tone="ok" />);
    const meter = screen.getByRole('meter');
    const [fill, ahead] = [...meter.children].map((child) => (child instanceof HTMLElement ? child.style : null));
    return { meter, fill, ahead };
  }

  it.each<[number, string]>([
    [250, '100'],
    [100, '100'],
    [42.5, '42.5'],
    [0, '0'],
    [-5, '0'],
    [Number.NaN, '0'],
    [Number.POSITIVE_INFINITY, '0'],
  ])('draws a value of %s at %s on its 0 to 100 scale', (value, want) => {
    const { meter, fill } = renderGauge(value);
    expect(meter.getAttribute('aria-valuenow')).toBe(want);
    expect(fill?.width).toBe(`${want}%`);
  });

  it('draws the way ahead only up to the end of the bar', () => {
    const { ahead } = renderGauge(50, 300);
    expect(ahead?.left).toBe('50%');
    expect(ahead?.width).toBe('50%');
  });
});
