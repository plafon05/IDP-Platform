export type Department = { id: string; name: string; parent_id: string | null; revision: number };
export type Position = { id: string; name: string; qualification: string | null; revision: number };
export const positionLabel = (p: Position) => p.qualification ? p.name + ' · ' + p.qualification : p.name;
