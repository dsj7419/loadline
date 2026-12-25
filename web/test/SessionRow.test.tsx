// @vitest-environment jsdom
import { signal } from '@preact/signals';
import { cleanup, render, screen } from '@testing-library/preact';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { SessionRow } from '../src/components/SessionRow';
import { sessionOf } from './fixtures';
import { now, waiting } from './render';

describe('SessionRow', () => {
  function renderRow(fields: Parameters<typeof sessionOf>[0]) {
    const onOpen = vi.fn();
    const onAction = vi.fn();
    render(
      <ul>
        <SessionRow
          session={sessionOf(fields)}
          now={signal(now)}
          contextAlertPct={85}
          onOpen={onOpen}
          action="Dismiss"
          onAction={onAction}
        />
      </ul>,
    );
    return { row: screen.getByRole('listitem'), button: screen.getByRole('button', { name: / Main$/ }), onOpen, onAction };
  }

  it('shows the figures of a session', () => {
    const { row } = renderRow({
      ...waiting,
      account: 'Main',
      model: 'Opus 5.5',
      contextPct: 31,
      contextLeft: 138_000,
      share: 0.41,
      costUSD: 9.3,
      subagents: 2,
    });

    for (const text of [
      'Needs you',
      'copper-lantern',
      'Main',
      'Opus 5.5',
      'xhigh',
      '31%',
      '138k left',
      "~41% of Main's last hour",
      '$9.30',
      'waiting 1m 12s (permission prompt)',
      '2 subagents',
    ]) {
      expect(row.textContent).toContain(text);
    }
  });

  it('describes the row by its model', () => {
    renderRow({ model: 'Opus 5.5', effort: 'xhigh' });
    expect(screen.getByRole('button', { description: 'Opus 5.5 · xhigh' })).toBeTruthy();
  });

  it('gives no description when the model is unknown', () => {
    renderRow({ model: '', effort: '' });
    expect(screen.getByRole('button', { description: '' })).toBeTruthy();
  });

  it('leaves out subagents and share when there are none', () => {
    const { row } = renderRow({ subagents: 0, share: 0 });
    expect(row.textContent).not.toMatch(/subagent/);
    expect(row.textContent).not.toMatch(/last hour/);
  });

  it('marks a session that was lost', () => {
    const { row } = renderRow({ state: 'ended', lost: true });
    expect(row.textContent).toContain('lost');
  });

  it('opens on Space as well as on click', async () => {
    const user = userEvent.setup();
    const { button, onOpen } = renderRow({});
    button.focus();
    await user.keyboard(' ');
    await user.click(button);
    expect(onOpen).toHaveBeenCalledTimes(2);
  });

  it('offers Dismiss only for a session whose process has exited', () => {
    renderRow({ state: 'error', exited: false });
    expect(screen.queryByRole('button', { name: /^Dismiss/ })).toBeNull();
    cleanup();

    renderRow({ state: 'error', exited: true });
    expect(screen.getByRole('button', { name: /^Dismiss/ }).textContent).toBe('Dismiss');
  });

  it('names the session on its Dismiss button', () => {
    renderRow({ state: 'ended', exited: true, name: 'copper-lantern' });
    expect(screen.getByRole('button', { name: 'Dismiss copper-lantern' })).toBeTruthy();
    cleanup();

    renderRow({ state: 'ended', exited: true, name: '', id: '6d1f0c2a-41b7-4e5d-9a83-2f7c1e0b9d41' });
    expect(screen.getByRole('button', { name: 'Dismiss 6d1f0c2a' })).toBeTruthy();
  });

  it('dismisses without opening the details, and opens them without dismissing', async () => {
    const user = userEvent.setup();
    const { button, onOpen, onAction } = renderRow({ id: 'a', state: 'ended', exited: true });
    await user.click(screen.getByRole('button', { name: /^Dismiss/ }));
    expect(onAction.mock.calls).toEqual([[expect.objectContaining({ id: 'a' })]]);
    expect(onOpen).not.toHaveBeenCalled();

    await user.click(button);
    expect(onOpen.mock.calls).toEqual([['a']]);
    expect(onAction).toHaveBeenCalledTimes(1);
  });
});
