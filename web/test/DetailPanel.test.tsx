// @vitest-environment jsdom
import { signal } from '@preact/signals';
import { render, screen } from '@testing-library/preact';
import { describe, expect, it, vi } from 'vitest';
import { DetailPanel } from '../src/components/DetailPanel';
import { sessionOf } from './fixtures';
import { now } from './render';

describe('DetailPanel', () => {
  function renderPanel(fields: Parameters<typeof sessionOf>[0]) {
    render(<DetailPanel session={sessionOf(fields)} now={signal(now)} stale={false} notice={null} onClose={vi.fn()} />);
    return screen.getByRole('dialog');
  }

  function assignedTo(dialog: HTMLElement): Element | null {
    return [...dialog.querySelectorAll('dt')].find((dt) => dt.textContent === 'Assigned to')?.nextElementSibling ?? null;
  }

  it('shows the assignment in the detail panel', () => {
    expect(assignedTo(renderPanel({ assignedAccount: 'B', assignedBy: 'harbor-*' }))?.textContent).toBe('B (harbor-*)');
  });

  it('shows no assignment when the project belongs to no account', () => {
    expect(assignedTo(renderPanel({ assignedAccount: '', assignedBy: '' }))).toBeNull();
  });

  it('renders the assigned-to pattern as text, never markup', () => {
    const markup = '<img src=x onerror=alert(1)>';
    const dialog = renderPanel({ assignedAccount: 'B', assignedBy: markup });
    expect(dialog.querySelector('img')).toBeNull();
    expect(assignedTo(dialog)?.textContent).toBe(`B (${markup})`);
  });
});
