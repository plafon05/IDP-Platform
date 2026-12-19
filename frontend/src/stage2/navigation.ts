import {
  Bell, BookOpen, Brain, BriefcaseBusiness, ChartNoAxesCombined, ClipboardCheck, ClipboardList,
  GraduationCap, Network, Settings, Target, UserRound, Users,
} from 'lucide-react';

export type Area = 'personal' | 'team' | 'hr';
type Access = { manager: boolean; hr: boolean; globalHR: boolean };

export const areas = {
  personal: 'Личное пространство', team: 'Руководитель', hr: 'HR-администратор',
};

export const sections = [
  { id: 'profile', path: '/profile', title: 'Мой профиль', area: 'personal', icon: UserRound, description: 'Учётная запись и настройки доступа.' },
  { id: 'talent', path: '/competencies', title: 'Мои компетенции', area: 'personal', icon: Brain, description: 'Требования должности, оценки и карьерные цели.' },
  { id: 'development', path: '/my-plan', title: 'Мой ИПР', area: 'personal', icon: ClipboardList, description: 'Задания, контрольные точки и прогресс развития.' },
  { id: 'adaptation', path: '/adaptation', title: 'Адаптация', area: 'personal', icon: Target, description: 'Персональные планы адаптации.' },
  { id: 'person-learning', path: '/learning', title: 'Обучение', area: 'personal', icon: GraduationCap, description: 'Проверочные тесты и результаты внешнего обучения.' },
  { id: 'notifications', path: '/notifications', title: 'Уведомления', area: 'personal', icon: Bell, description: 'События по вашим планам, заданиям и оценкам.' },
  { id: 'team', path: '/team', title: 'Команда', area: 'team', icon: Users, description: 'Сотрудники в вашей области доступа и их профили развития.' },
  { id: 'assessment', path: '/assessment', title: 'Оценка', area: 'team', icon: ClipboardCheck, description: 'Выберите сотрудника для просмотра и оценки компетенций.' },
  { id: 'team-plans', path: '/team-plans', title: 'ИПР команды', area: 'team', icon: ClipboardList, description: 'Индивидуальные планы развития сотрудников вашей команды.' },
  { id: 'programs', path: '/programs', title: 'Планы развития', area: 'team', icon: BookOpen, description: 'Личные программы развития и общая библиотека.' },
  { id: 'employees', path: '/employees', title: 'Сотрудники', area: 'hr', icon: Users, description: 'Кадровый справочник и управление доступом сотрудников.' },
  { id: 'departments', path: '/departments', title: 'Оргструктура', area: 'hr', icon: Network, description: 'Подразделения и их место в структуре организации.' },
  { id: 'positions', path: '/positions', title: 'Кадровые должности', area: 'hr', icon: BriefcaseBusiness, description: 'Справочник должностей и сопоставление с профилями.' },
  { id: 'talentCatalog', path: '/catalog', title: 'Компетенции', area: 'hr', icon: Brain, description: 'Каталог компетенций, группы и шкалы уровней.' },
  { id: 'career-catalog', path: '/career', title: 'Карьерные профили', area: 'hr', icon: Target, description: 'Требования профилей должностей и карьерные маршруты.' },
  { id: 'adaptation-admin', path: '/adaptation-templates', title: 'Шаблоны адаптации', area: 'hr', icon: ClipboardList, description: 'Шаблоны и результаты назначения персональных планов.', global: true },
  { id: 'learning', path: '/lms', title: 'Настройки LMS', area: 'hr', icon: GraduationCap, description: 'Источники внешнего обучения и каталог курсов.', global: true },
  { id: 'integrations', path: '/integrations', title: 'Интеграции', area: 'hr', icon: Settings, description: 'Синхронизация кадровых данных, сопоставления и история операций.', global: true },
  { id: 'tests', path: '/tests', title: 'Библиотека тестов', area: 'shared', icon: ClipboardCheck, description: 'Версии проверочных тестов и управление публикацией.' },
  { id: 'reserve', path: '/reserve', title: 'Кадровый резерв', area: 'shared', icon: Users, description: 'Кандидаты, рекомендации руководителей и решения HR.' },
  { id: 'analytics', path: '/analytics', title: 'Аналитика', area: 'shared', icon: ChartNoAxesCombined, description: 'Показатели развития и отчёты по доступной области.' },
] as const;

export type Section = typeof sections[number];
export type NavigationItem = { section: Section; area: Area; title: string };

export function availableSections({ manager, hr, globalHR }: Access): NavigationItem[] {
  return sections.flatMap(section => {
    const { area, id } = section;
    if (area === 'team' && !manager && !(id === 'programs' && globalHR)) return [];
    if (area === 'hr' && (!hr || 'global' in section && !globalHR)) return [];
    if (area === 'shared' && !manager && !(id === 'tests' ? globalHR : hr)) return [];
    return [{
      section,
      area: area === 'shared' ? (hr ? 'hr' : 'team') : area === 'team' && id === 'programs' && !manager ? 'hr' : area,
      title: id === 'talent' && !hr ? 'Компетенции' : section.title,
    }];
  });
}
