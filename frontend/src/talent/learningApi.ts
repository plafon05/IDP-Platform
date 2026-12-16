export type Course = { source_id: string; course_id: string; title: string; url: string; competency_ids: string[] };
export type Learning = { source_id: string; configuration_error?: boolean; connected: boolean; status: {source_id: string; feed: string; last_success?: string; last_error?: string}[]; courses: Course[] };
export const coursePath='/talent/learning/courses';
export const courseKey=(course: Course)=>JSON.stringify([course.source_id,course.course_id]);
