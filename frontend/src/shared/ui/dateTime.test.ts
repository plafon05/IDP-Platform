import { describe, expect, it } from 'vitest';
import { formatCalendarDate, formatDateTime, formatInstantDate, normalizeTimeZone, toOrganizationInstant } from './dateTime';

describe('organizational dates and deadlines', () => {
  it('keeps calendar dates and displays instants with minutes, time zone and the correct day', () => {
    expect(formatCalendarDate('2026-12-01')).toBe('01.12.2026');
    expect(formatDateTime('2026-12-01', 'America/Los_Angeles')).toBe('01.12.2026');
    expect(formatDateTime('2026-12-01T21:05:55Z', 'Europe/Moscow')).toBe('02.12.2026, 00:05 (Europe/Moscow)');
    expect(formatInstantDate('2026-12-01T01:00:00Z', 'America/Los_Angeles')).toBe('30.11.2026');
    expect(formatDateTime(null, 'UTC')).toBe('—');
    expect(normalizeTimeZone('invalid')).toBe('UTC');
  });

  it('converts a calendar day and clock time from the organization zone to UTC', () => {
    expect(toOrganizationInstant('2026-12-01', '00:05', 'Europe/Moscow')).toBe('2026-11-30T21:05:00.000Z');
    expect(toOrganizationInstant('2026-07-01', '12:00', 'America/New_York')).toBe('2026-07-01T16:00:00.000Z');
    expect(toOrganizationInstant('2026-12-01', '12:00', 'America/New_York')).toBe('2026-12-01T17:00:00.000Z');
  });

  it('rejects invalid dates and nonexistent or ambiguous wall times', () => {
    expect(toOrganizationInstant('2026-02-30', '12:00', 'UTC')).toBeUndefined();
    expect(toOrganizationInstant('2026-12-01', '24:00', 'UTC')).toBeUndefined();
    expect(toOrganizationInstant('2026-03-08', '02:30', 'America/New_York')).toBeUndefined();
    expect(toOrganizationInstant('2026-11-01', '01:30', 'America/New_York')).toBeUndefined();
  });
});
