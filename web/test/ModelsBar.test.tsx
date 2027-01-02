// @vitest-environment jsdom
import { render, screen } from '@testing-library/preact';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { ModelsBar } from '../src/components/ModelsBar';
import { modelOf } from './fixtures';
import './render';

describe('ModelsBar', () => {
  it('asks for the other period when its button is pressed', async () => {
    const user = userEvent.setup();
    const onRange = vi.fn();
    render(<ModelsBar today={[]} week={[]} range="today" onRange={onRange} />);
    await user.click(screen.getByRole('button', { name: '7 days' }));
    expect(onRange).toHaveBeenCalledWith('week');
  });

  it('names models from their IDs', () => {
    render(
      <ModelsBar
        today={[modelOf({ model: 'claude-opus-5-5', costUSD: 3 }), modelOf({ model: 'claude-haiku-5-5-20261001', costUSD: 1 })]}
        week={[]}
        range="today"
        onRange={() => {}}
      />,
    );
    const legend = screen.getAllByRole('listitem').map((item) => item.textContent);
    expect(legend).toEqual([expect.stringMatching(/^Opus 5\.5 75%/), expect.stringMatching(/^Haiku 5\.5 25%/)]);
  });

  it('shows that a model was used, however little of the usage is its own', () => {
    const today = [modelOf({ model: 'claude-opus-5-5', costUSD: 23.25 }), modelOf({ model: 'claude-haiku-5-5', costUSD: 0.03 })];
    render(<ModelsBar today={today} week={[]} range="today" onRange={() => {}} />);
    const legend = screen.getAllByRole('listitem').map((item) => item.textContent);
    expect(legend).toEqual(['Opus 5.5 >99% $23.25', 'Haiku 5.5 <1% $0.03']);
  });

  it('says when there is no usage yet', () => {
    render(<ModelsBar today={[]} week={[]} range="today" onRange={() => {}} />);
    expect(screen.getByText(/no model usage today/i)).toBeTruthy();
  });
});
