// @vitest-environment jsdom
import { render } from '@testing-library/preact';
import { useEffect } from 'preact/hooks';
import { describe, expect, it } from 'vitest';
import './render';

let following = 0;

function Follower() {
  useEffect(() => {
    following += 1;
    return () => {
      following -= 1;
    };
  }, []);
  return null;
}

describe('the page after a test', () => {
  it('has an effect while a test shows a component', () => {
    render(<Follower />);
    expect(following).toBe(1);
  });

  it('has none of the test before', () => {
    expect(following).toBe(0);
  });
});
