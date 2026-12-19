import { createContext, useContext } from 'react';

export const OrganizationTimeZone = createContext('UTC');
export const useOrganizationTimeZone = () => useContext(OrganizationTimeZone);

const datePattern = /^(\d{4})-(\d{2})-(\d{2})$/;
const timePattern = /^(?:[01]\d|2[0-3]):[0-5]\d$/;
const formatters = new Map<string, Intl.DateTimeFormat>();

export function normalizeTimeZone(zone?: string): string {
  if (!zone) return 'UTC';
  try {
    new Intl.DateTimeFormat('ru-RU', { timeZone: zone });
    return zone;
  } catch {
    return 'UTC';
  }
}

export function formatCalendarDate(value?: string | null): string {
  const match = value?.match(datePattern);
  return match ? `${match[3]}.${match[2]}.${match[1]}` : '—';
}

function formatter(zone: string) {
  const existing = formatters.get(zone);
  if (existing) return existing;
  const value = new Intl.DateTimeFormat('ru-RU', {
    timeZone: zone,
    year: 'numeric', month: '2-digit', day: '2-digit',
    hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
  });
  formatters.set(zone, value);
  return value;
}

export function formatDateTime(value: string | null | undefined, zone: string): string {
  if (!value) return '—';
  if (datePattern.test(value)) return formatCalendarDate(value);
  const date = new Date(value);
  if (!Number.isFinite(date.getTime())) return '—';
  return `${formatter(zone).format(date)} (${zone})`;
}

export function formatInstantDate(value: string, zone: string): string {
  const date = new Date(value);
  if (!Number.isFinite(date.getTime())) return '—';
  const parts = formatter(zone).formatToParts(date);
  return parts.filter(part => part.type === 'day' || part.type === 'month' || part.type === 'year')
    .map(part => part.value).join('.');
}

export function useDateTime() {
  const zone = useOrganizationTimeZone();
  return (value: string | null | undefined) => formatDateTime(value, zone);
}

function wallTimeAsUTC(instant: number, zone: string): number {
  const parts = Object.fromEntries(formatter(zone).formatToParts(instant).map(part => [part.type, part.value]));
  return Date.parse(`${parts.year}-${parts.month}-${parts.day}T${parts.hour}:${parts.minute}:00Z`);
}

// Compare candidate offsets on both sides of a zone transition. Reject skipped
// and repeated local times so a test is never assigned with an unintended deadline.
export function toOrganizationInstant(date: string, time: string, zone: string): string | undefined {
  if (!datePattern.test(date) || !timePattern.test(time)) return;
  const wallTime = Date.parse(`${date}T${time}:00Z`);
  if (!Number.isFinite(wallTime) || new Date(wallTime).toISOString().slice(0, 10) !== date) return;
  const day = 86_400_000;
  const offsets = new Set([wallTime - day, wallTime, wallTime + day].map(sample => wallTimeAsUTC(sample, zone) - sample));
  const matching = Array.from(offsets, offset => wallTime - offset).filter(instant => wallTimeAsUTC(instant, zone) === wallTime);
  if (matching.length === 1) return new Date(matching[0]).toISOString();
}
