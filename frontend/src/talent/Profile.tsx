import { useDateTime } from '../shared/ui/dateTime';
import type { CareerGoal } from './api';
import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Alert, Button, Card, Form, Input, Modal, Select, Space, Spin, Statistic, Table, Tabs, Tag, Typography } from 'antd';
import { Link, useSearchParams } from 'react-router-dom';
import { PersonTests } from './Testing';
import { DevelopmentRecommendations, PersonLearning } from './Learning';
import { TalentError } from './Catalog';
import { catalogKey, catalogPath, required, talentPath, type AssessmentMode, type Catalog, type Gap, type HistoryRecord, type PositionReport, type Request, type TalentProfile } from './api';

const modeLabels: Record<AssessmentMode, string> = {
  self: 'Самооценка', pending: 'Ожидает подтверждения', final: 'Окончательная', rejected: 'Отклонена',
};
type AssessmentEditor = { report: PositionReport; gap: Gap; kind: 'self' | 'manager' | 'decision'; requestId: string };
type AssessmentForm = { mode?: 'pending' | 'final'; level?: number; basis?: string; decision?: 'confirm' | 'reject' };

function GapCard({ report, title, catalog, profile, onAssess }: {
  report: PositionReport; title: string; catalog: Catalog; profile: TalentProfile;
  onAssess: (report: PositionReport, gap: Gap, kind: AssessmentEditor['kind']) => void;
}) {
  const competencies = new Map(catalog.competencies.map(item => [item.id, item]));
  const level = (row: Gap, value: number | null, empty: string) => {
    if (value === null) return <Typography.Text type="secondary">{empty}</Typography.Text>;
    const scale = competencies.get(row.competency_id)?.levels.find(item => item.level === value);
    return <span className="profile-level"><strong>{scale?.name || value}</strong>{scale?.description && <small>{scale.description}</small>}</span>;
  };
  return <Card title={`${title} · ${report.name} · версия ${report.version}`}>
    <Table<Gap> rowKey="competency_id" size="small" dataSource={report.gap} scroll={{ x: 900 }}
      locale={{ emptyText: 'Требований нет' }} columns={[
        { title: 'Компетенция', render: (_, row) => competencies.get(row.competency_id)?.name || row.competency_id },
        { title: 'Требование', render: (_, row) => level(row, row.level, '') },
        { title: 'Самооценка', render: (_, row) => level(row, row.self, 'Нет самооценки') },
        { title: 'Предварительная', render: (_, row) => level(row, row.pending, 'Нет') },
        { title: 'Окончательная', render: (_, row) => level(row, row.final, 'Не оценена') },
        { title: 'Дефицит', render: (_, row) => {
          if (row.status === 'not_assessed') return <Tag>Недостаточно данных</Tag>;
          if (row.status === 'deficit') return <Tag color="orange">Дефицит {row.delta}</Tag>;
          return <Tag color="green">Требование выполнено</Tag>;
        } },
        ...(profile.can_self || profile.can_assess ? [{ title: 'Действия', render: (_: unknown, row: Gap) => <Space direction="vertical">
          {profile.can_self && <Button size="small" onClick={() => onAssess(report, row, 'self')}>Самооценка</Button>}
          {profile.can_assess && <Button size="small" onClick={() => onAssess(report, row, 'manager')}>Оценить</Button>}
          {profile.can_assess && row.pending_id && <Button size="small" onClick={() => onAssess(report, row, 'decision')}>Рассмотреть</Button>}
        </Space> }] : []),
      ]} />
  </Card>;
}

function History({ request, path, catalog }: { request: Request; path: string; catalog: Catalog }) {
  const date = useDateTime();
  const [cursors, setCursors] = useState<string[]>([]);
  const cursor = cursors[cursors.length - 1];
  const history = useQuery({
    queryKey: ['talent', path, 'history', cursor],
    queryFn: () => request<HistoryRecord[]>(path + '/history' + (cursor ? '?before=' + cursor : '')),
  });
  const labels = new Map(catalog.competencies.map(item => [item.id, item.name]));
  const profiles = new Map(catalog.profiles.map(item => [item.id, item.name]));
  return <Card title="История оценок">
    <TalentError error={history.error} />
    <Table<HistoryRecord> rowKey="id" size="small" loading={history.isPending} dataSource={history.data} pagination={false}
      scroll={{ x: 900 }} locale={{ emptyText: 'На этой странице оценок нет' }} columns={[
        { title: 'Дата', render: (_, row) => date(row.created_at) },
        { title: 'Компетенция', render: (_, row) => labels.get(row.competency_id) || row.competency_id },
        { title: 'Решение', render: (_, row) => row.resolves_id && row.mode === 'final' ? 'Подтверждена' : modeLabels[row.mode] },
        { title: 'Уровень', dataIndex: 'level' },
        { title: 'Основание', dataIndex: 'basis' },
        { title: 'Профиль при оценке', render: (_, row) => `${profiles.get(row.profile_id) || row.profile_id} · версия ${row.profile_version}` },
        { title: 'Автор', dataIndex: 'author_id' },
      ]} />
    <Space>
      <Button disabled={!cursor} onClick={() => setCursors(previous => previous.slice(0, -1))}>Назад</Button>
      <Button disabled={history.data?.length !== 50} onClick={() => {
        const last = history.data?.[history.data.length - 1];
        if (last) setCursors(previous => [...previous, last.id]);
      }}>Далее</Button>
    </Space>
  </Card>;
}

export function PersonTalent({ request, employee, name }: { request: Request; employee: string; name?: string }) {
  const date = useDateTime();
  const [params, setParams] = useSearchParams();
  const [selection, setSelection] = useState<string>();
  const [editor, setEditor] = useState<AssessmentEditor | null>(null);
  const client = useQueryClient();
  const path = talentPath + '/people/' + employee;
  const queryKey = ['talent', path];
  const catalog = useQuery({ queryKey: catalogKey, queryFn: () => request<Catalog>(catalogPath) });
  const profile = useQuery({ queryKey, queryFn: () => request<TalentProfile>(path) });
  const saveGoal = useMutation({
    mutationFn: (value: { profile_id: string; version: number; revision: number }) => request(path + '/career-goal', value, 'PUT'),
    onSuccess: async () => { setSelection(undefined); await client.invalidateQueries({ queryKey }); },
  });
  const saveAssessment = useMutation({
    mutationFn: ({ edit, values }: { edit: AssessmentEditor; values: AssessmentForm }) => {
      if (edit.kind === 'decision') {
        return request(path + '/assessments/' + edit.gap.pending_id + '/decision', {
          decision: values.decision, basis: values.basis, request_id: edit.requestId,
        });
      }
      return request(path + '/assessments', {
        profile_id: edit.report.profile_id, version: edit.report.version, competency_id: edit.gap.competency_id,
        mode: edit.kind === 'self' ? 'self' : values.mode, level: values.level, basis: values.basis ?? '', request_id: edit.requestId,
      });
    },
    onSuccess: async () => { setEditor(null); await client.invalidateQueries({ queryKey }); },
  });
  if (catalog.isPending || profile.isPending) return <Spin tip="Загрузка профиля развития"><div style={{ minHeight: 80 }} /></Spin>;
  if (catalog.isError || profile.isError) return <Space direction="vertical">
    <TalentError error={catalog.error || profile.error} />
    <Button onClick={() => { void catalog.refetch(); void profile.refetch(); }}>Обновить</Button>
  </Space>;
  const data = profile.data;
  const transition = data.transitions.find(item => item.profile_id === selection);
  const competency = catalog.data.competencies.find(item => item.id === editor?.gap.competency_id);
  const onAssess = (report: PositionReport, gap: Gap, kind: AssessmentEditor['kind']) => {
    saveAssessment.reset();
    setEditor({ report, gap, kind, requestId: crypto.randomUUID() });
  };
  const requestedTab = params.get('view');
  const canUseLearning = data.can_self || data.can_assess;
  const tabs = ['history', 'career', ...(canUseLearning ? ['learning'] : [])];
  const activeTab = requestedTab && tabs.includes(requestedTab) ? requestedTab : 'matrix';
  return <div className="stack">
    <Card title={name || 'Профиль развития'} extra={<Button onClick={() => void profile.refetch()} loading={profile.isFetching}>Обновить</Button>}>
      <div className="status-meta">
        <span>{data.personnel.position || 'Должность не указана'}</span>
        {data.personnel.department && <Tag>{data.personnel.department}</Tag>}
      </div>
      <Typography.Text type="secondary">Кадровые данные обновлены {date(data.personnel.synced_at)}</Typography.Text>
    </Card>
    {data.current && <div className="metrics-grid">
      <Card><Statistic title="Компетенций в профиле" value={data.current.gap.length} /></Card>
      <Card><Statistic title="С дефицитом уровня" value={data.current.gap.filter(gap => gap.status === 'deficit').length} /></Card>
      <Card><Statistic title="Без окончательной оценки" value={data.current.gap.filter(gap => gap.final === null).length} /></Card>
    </div>}
    <Tabs activeKey={activeTab} onChange={key => setParams(key === 'matrix' ? {} : {view:key})} items={[
      {key:'matrix',label:'Матрица компетенций',children:<div className="stack">
    {data.current ? <GapCard title="Текущий профиль" report={data.current} catalog={catalog.data} profile={data} onAssess={onAssess} />
      : <Alert type="info" showIcon message={data.personnel.mapping === 'unknown'
        ? 'Связанный кадровый профиль отсутствует в справочнике. Обратитесь к HR.' : 'Для текущей должности профиль ещё не назначен.'} />}
    {data.target && <GapCard title="Целевой профиль" report={data.target} catalog={catalog.data} profile={data} onAssess={onAssess} />}

      </div>},
      {key:'history',label:'История оценок',children:<History key={path} path={path} request={request} catalog={catalog.data} />},
      {key:'career',label:'Карьерные цели',children:<div className="stack">
    <Card title="Карьерная цель">
      {data.transitions.length > 0 ? <Space direction="vertical">
        {data.transitions.map(item => <Typography.Text key={item.profile_id}>{item.name} · {item.description}</Typography.Text>)}
        {data.can_self && <Space wrap>
          <Select aria-label="Целевая должность" placeholder="Выберите целевую должность" value={selection} style={{ minWidth: 260 }}
            onChange={setSelection} options={data.transitions.map(item => ({ value: item.profile_id, label: item.name }))} />
          <Button disabled={!transition} type="primary" loading={saveGoal.isPending} onClick={() => {
            if (transition) saveGoal.mutate({ profile_id: transition.profile_id, version: transition.version, revision: data.goal_revision });
          }}>Сохранить карьерную цель</Button>
        </Space>}
      </Space> : <Typography.Text type="secondary">Для текущего профиля карьерных переходов пока нет.</Typography.Text>}
      <TalentError error={saveGoal.error} />
    </Card>
    <CareerGoals path={path} request={request} />

      </div>},
      ...(canUseLearning ? [{key:'learning',label:'Обучение и тесты',children:<div className="stack">
    {(data.can_self || data.can_assess) && <PersonTests request={request} employee={employee} canSelf={data.can_self} canAssess={data.can_assess}/>}
    {(data.can_self || data.can_assess) && <PersonLearning request={request} employee={employee}/>}
    {(data.can_self || data.can_assess) && <DevelopmentRecommendations request={request} employee={employee} catalog={catalog.data}/>}


      </div>}] : []),
    ]}/>
    <Card title="ИПР и адаптация">
      <Table<TalentProfile['development'][number]> rowKey="plan_id" dataSource={data.development}
        locale={{ emptyText: 'Нет доступных сведений о планах' }} pagination={{pageSize: 5}}
        columns={[
          {title: 'План', render: (_, row) => <Link to={'/plans/' + row.plan_id}>{row.adaptation ? 'План адаптации' : 'ИПР'}</Link>},
          {title: 'Статус', render: (_, row) => ({active: 'Действует', completed: 'Завершён', cancelled: 'Отменён'})[row.status] ?? row.status},
          {title: 'Прогресс', render: (_, row) => row.progress === null ? 'Не рассчитано' : row.progress.toFixed(1) + '%'},
          {title: 'Актуализация', render: (_, row) => date(row.synced_at)},
        ]}/>
    </Card>
    <Modal open={!!editor} destroyOnHidden footer={null} onCancel={() => setEditor(null)}
      title={editor?.kind === 'decision' ? 'Решение по предварительной оценке' : editor?.kind === 'self' ? 'Самооценка' : 'Оценка руководителя'}>
      {editor && <Form<AssessmentForm> key={editor.requestId} layout="vertical" initialValues={{ mode: 'final', decision: 'confirm' }}
        onFinish={values => saveAssessment.mutate({ edit: editor, values })}>
        <Typography.Paragraph>{competency?.name} · {editor.report.name} · версия {editor.report.version}</Typography.Paragraph>
        {editor.kind === 'decision'
          ? <Form.Item name="decision" label="Решение" rules={required}><Select options={[
            { value: 'confirm', label: 'Подтвердить уровень' }, { value: 'reject', label: 'Отклонить оценку' },
          ]} /></Form.Item>
          : <Form.Item name="level" label="Уровень" rules={required}><Select options={competency?.levels.map(item => ({ value: item.level, label: `${item.name || item.level} · ${item.description}` }))} /></Form.Item>}
        {editor.kind === 'manager' && <Form.Item name="mode" label="Вид оценки" rules={required}><Select options={[
          { value: 'final', label: 'Окончательная' }, { value: 'pending', label: 'Предварительная' },
        ]} /></Form.Item>}
        <Form.Item name="basis" label={editor.kind === 'self' ? 'Комментарий' : 'Основание'} rules={editor.kind === 'self' ? [] : [{ required: true, whitespace: true, message: 'Укажите основание' }]}>
          <Input.TextArea maxLength={2000} />
        </Form.Item>
        <TalentError error={saveAssessment.error} />
        <Space><Button type="primary" htmlType="submit" loading={saveAssessment.isPending}>Сохранить оценку</Button>
          <Button onClick={() => setEditor(null)}>Отмена</Button></Space>
      </Form>}
    </Modal>
  </div>;
}

function CareerGoals({ path, request }: { path: string; request: Request }) {
  const [before, setBefore] = useState<number>();
  const goals = useQuery({
    queryKey: ['talent', path, 'career-goals', before],
    queryFn: () => request<CareerGoal[]>(path + '/career-goals' + (before ? '?before=' + before : '')),
  });
  const date = useDateTime();
  return <Card title="История карьерных целей">
    <TalentError error={goals.error} />
    <Table<CareerGoal> rowKey="id" size="small" loading={goals.isPending} dataSource={goals.data} pagination={false}
      locale={{ emptyText: 'Карьерных целей пока нет' }} columns={[
        { title: 'Цель', dataIndex: 'name' },
        { title: 'Версия требований', dataIndex: 'version' },
        { title: 'Начало', render: (_, goal) => date(goal.started_at) },
        { title: 'Окончание', render: (_, goal) => goal.ended_at ? date(goal.ended_at) : 'Действует' },
      ]} />
    <Space>
      {before !== undefined && <Button onClick={() => setBefore(undefined)}>Последние цели</Button>}
      {goals.data?.length === 50 && <Button onClick={() => setBefore(goals.data?.[49].revision)}>Более ранние цели</Button>}
    </Space>
  </Card>;
}
