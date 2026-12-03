import { describe, expect, it } from 'vitest';
import { unassignedNotice } from './api';

describe('unassignedNotice', () => {
  it('is null when the import left nothing unassigned', () => {
    expect(unassignedNotice(undefined)).toBeNull();
    expect(unassignedNotice([])).toBeNull();
  });
  it('names each unassigned issue on its own line', () => {
    const msg = unassignedNotice(['NEW-2: bob@example.com', 'NEW-5: ann@example.com']);
    expect(msg).toContain('unassigned');
    expect(msg?.split('\n').slice(1)).toEqual(['NEW-2: bob@example.com', 'NEW-5: ann@example.com']);
  });
});
