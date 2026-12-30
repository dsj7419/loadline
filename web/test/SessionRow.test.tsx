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

  it('says that the context left is an estimate, when it is', () => {
    const { row } = renderRow({ contextPct: 75, contextLeft: 100_000, contextLeftEstimated: true });
    expect(row.querySelector('.ctx-text')?.textContent).toBe('75% · about 100k left');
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

  it("marks a session that runs on another account than its project's, as a fact", () => {
    const { row } = renderRow({ account: 'Main', assignedAccount: 'B', mismatch: true });
    const marker = row.querySelector('.meta-assignment');
    expect(marker?.textContent).toBe('runs on Main; project assigned to B');
    expect(marker?.querySelectorAll('a, button, [role]')).toHaveLength(0);
  });

  it("shows no marker for a session on its project's account, or with none", () => {
    const onProject = renderRow({ account: 'Main', assignedAccount: 'Main', mismatch: false });
    expect(onProject.row.querySelector('.meta-assignment')).toBeNull();
    cleanup();

    const none = renderRow({ account: 'Main', assignedAccount: '', mismatch: false });
    expect(none.row.querySelector('.meta-assignment')).toBeNull();
  });

  it('shows a needs-you row’s waiting-on short form and assignment marker as distinct, non-truncating meta-items', () => {
    const { row } = renderRow({
      ...waiting,
      waitTool: 'Edit',
      waitTarget: '…/tracker/view.go',
      account: 'Main',
      assignedAccount: 'B',
      mismatch: true,
    });
    const time = row.querySelector('.meta-time');
    const marker = row.querySelector('.meta-assignment');
    expect(time?.textContent).toContain('Edit …/tracker/view.go');
    expect(marker?.textContent).toBe('runs on Main; project assigned to B');
    // Two separate meta-items: the one-line time with its ellipsis never
    // swallows the marker, and the marker, free of that treatment, wraps at a
    // narrow width rather than cutting its text.
    expect(marker?.classList.contains('meta-time')).toBe(false);
    expect(time?.contains(marker ?? null)).toBe(false);
  });

  it('shows the tool on a row that needs you', () => {
    const { row } = renderRow({ ...waiting, waitTool: 'Edit', waitReason: 'permission prompt' });
    expect(row.textContent).toContain('Edit');
  });

  it('shows the tool and its shortened target on a row that needs you', () => {
    const { row } = renderRow({ ...waiting, waitTool: 'Edit', waitTarget: '…/memory/notes.md', waitReason: 'permission prompt' });
    const time = row.querySelector('.meta-time');
    expect(time?.textContent).toContain('Edit …/memory/notes.md');
    // The layout cuts the line; its title gives the whole of it.
    expect(time?.getAttribute('title')).toBe(time?.textContent);
  });

  it('shows the tool alone for a prompt that was spooled', () => {
    const { row } = renderRow({ ...waiting, waitTool: 'Edit', waitTarget: '', waitReason: 'permission prompt' });
    const time = row.querySelector('.meta-time');
    expect(time?.textContent).toContain('Edit');
    expect(time?.textContent).not.toContain('…');
  });

  it('gives the time no title on a row that does not need you', () => {
    const { row } = renderRow({ state: 'working' });
    expect(row.querySelector('.meta-time')?.getAttribute('title')).toBeNull();
  });

  it('renders a target as text, never markup', () => {
    const markup = '<img src=x onerror=alert(1)>';
    const { row } = renderRow({ ...waiting, waitTool: 'Edit', waitTarget: markup });
    expect(row.querySelector('img')).toBeNull();
    expect(row.textContent).toContain(markup);
  });

  it('renders a tool name as text, never markup', () => {
    const markup = '<img src=x onerror="alert(1)"> "it\u2019s" \u4e2d\u6587';
    const veryLong = `tool_${'x'.repeat(220)}_name`;
    const { row } = renderRow({ ...waiting, waitTool: `${markup} ${veryLong}` });
    expect(row.querySelector('img')).toBeNull();
    expect(row.textContent).toContain(markup);
    expect(row.textContent).toContain(veryLong);
  });

  it('marks a new prompt as new', () => {
    const base = { ...waiting, waitTool: 'Edit', waitSince: '2026-11-21T17:58:48Z' };
    const row = (fields: Parameters<typeof sessionOf>[0]) => (
      <ul>
        <SessionRow
          session={sessionOf(fields)}
          now={signal(now)}
          contextAlertPct={85}
          onOpen={vi.fn()}
          action="Dismiss"
          onAction={vi.fn()}
        />
      </ul>
    );
    const { rerender } = render(row(base));
    const item = screen.getByRole('listitem');
    expect(item.className).not.toContain('waiting-changed');

    rerender(row({ ...base, waitSince: '2026-11-21T17:59:30Z' }));
    expect(screen.getByRole('listitem').className).toContain('waiting-changed');
  });

  // A restarted server knows the same time to the millisecond only.
  it.each(['2026-11-21T17:58:48.123Z', null])('does not mark a row whose prompt goes on or has cleared: %s', (waitSince) => {
    const base = { ...waiting, waitTool: 'Edit', waitSince: '2026-11-21T17:58:48Z' };
    const row = (fields: Parameters<typeof sessionOf>[0]) => (
      <ul>
        <SessionRow
          session={sessionOf(fields)}
          now={signal(now)}
          contextAlertPct={85}
          onOpen={vi.fn()}
          action="Dismiss"
          onAction={vi.fn()}
        />
      </ul>
    );
    const { rerender } = render(row({ ...base, waitSince: '2026-11-21T17:58:48.123456789Z' }));
    rerender(row({ ...base, waitSince }));
    expect(screen.getByRole('listitem').className).not.toContain('waiting-changed');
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
