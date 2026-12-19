export type Request = <T>(path: string, body?: unknown, method?: string) => Promise<T>;
export type Group = { id: string; name: string };
export type ScaleLevel = { level: number; description: string; name: string | null };
export type Competency = { id: string; group_id: string; name: string; description: string; revision: number; levels: ScaleLevel[] };
export type PositionProfile = { id: string; name: string; version: number };
export type ProfileRef = { profile_id: string; version: number };
export type Requirement = { competency_id: string; level: number };
export type ProfileVersion = ProfileRef & { created_at: string; requirements: Requirement[] };
export type Transition = { from_profile_id: string; to_profile_id: string; description: string };
export type Catalog = { can_manage: boolean; groups: Group[]; competencies: Competency[]; profiles: PositionProfile[]; transitions: Transition[] };
export type Gap = Requirement & {
  final: number | null; self: number | null; pending: number | null; pending_id: string | null;
  status: 'met' | 'deficit' | 'not_assessed'; delta: number | null;
};
export type PositionReport = ProfileRef & { name: string; gap: Gap[] };
export type TalentProfile = {
  employee_id: string;
  personnel: { position: string; position_id: string | null; department: string | null; synced_at: string; mapping: 'matched' | 'unassigned' | 'unknown' };
  current: PositionReport | null; target: PositionReport | null; goal_revision: number;
  transitions: (ProfileRef & { name: string; description: string })[];
  can_self: boolean; can_assess: boolean;
  development: { plan_id: string; adaptation: boolean; status: string; progress: number | null; occurred_at: string; synced_at: string }[];
};
export type AssessmentMode = 'self' | 'pending' | 'final' | 'rejected';
export type HistoryRecord = {
  id: string; author_id: string; competency_id: string; level: number; mode: AssessmentMode;
  basis: string; profile_id: string; profile_version: number; created_at: string; resolves_id: string | null;
};

export const talentPath = '/talent';
export const catalogKey = ['talent', 'catalog'];
export const catalogPath = talentPath + '/catalog';
export const required = [{ required: true, message: 'Обязательное поле' }];

export type CareerGoal = ProfileRef & { id: string; revision: number; name: string; started_at: string; ended_at: string | null };
