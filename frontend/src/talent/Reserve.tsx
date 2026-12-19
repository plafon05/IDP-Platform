import { useDateTime } from '../shared/ui/dateTime';
import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Alert, Button, Card, Checkbox, Form, Input, InputNumber, Modal, Select, Space, Table } from 'antd';
import { catalogKey, catalogPath, required, type Catalog, type Request } from './api';

type Criterion = {
  profile_id: string; profile_version: number; revision: number; max_gap: number; min_results: number; active: boolean;
};
type Candidate = {
  id: string; name: string; active: boolean; screening: string; gap: number; missing: number; plans: number; tests: number; courses: number;
  included: boolean; decision_revision: number; manager_recommended: boolean; can_decide: boolean; can_recommend: boolean;
  items: { competency_id: string; name: string; required: number; final: number | null; deficit: number | null }[];
};
type Candidates = { items: Candidate[]; next: string; criteria: Criterion };
type LogEntry = { command_id: string; author_id: string; reason: string; created_at: string; profile_version: number; included?: boolean };
const root = '/talent/reserve';
const states: Record<string, string> = {
  recommended: 'Соответствует критериям', not_matched: 'Критерии не выполнены',
  insufficient_data: 'Недостаточно данных', disabled: 'Отбор отключён', inactive: 'Сотрудник неактивен',
};

export function Reserve({ request, canConfigure }: { request: Request; canConfigure: boolean }) {
  const date = useDateTime();
  const cache = useQueryClient();
  const [profile, setProfile] = useState('');
  const [history, setHistory] = useState<Candidate>();
  const [action, setAction] = useState<{ row: Candidate; included?: boolean; command: string }>();
  const [cursor, setCursor] = useState('');
  const [criterion, setCriterion] = useState<Criterion>();
  const criteria = useQuery({ queryKey: ['reserve-criteria'], queryFn: () => request<Criterion[]>(root + '/criteria') });
  const catalog = useQuery({ queryKey: catalogKey, queryFn: () => request<Catalog>(catalogPath) });
  const query = useQuery({ queryKey: ['reserve', profile, cursor], enabled: !!profile,
    queryFn: () => request<Candidates>(root + '/candidates/' + profile + '?after=' + cursor) });
  const personPath = (id: string) => '/talent/people/' + id + '/reserve/' + profile;
  const logs = useQuery({ queryKey: ['reserve-history', history?.id, profile], enabled: !!history,
    queryFn: () => request<{ decisions: LogEntry[]; recommendations: LogEntry[] }>(personPath(history!.id)) });
  const save = useMutation({
    mutationFn: ({ path, payload, method }: { path: string; payload: object; method: string }) => request(path, payload, method),
    onSuccess: async () => {
      setAction(undefined); setCriterion(undefined);
      await Promise.all([cache.invalidateQueries({ queryKey: ['reserve'] }), cache.invalidateQueries({ queryKey: ['reserve-criteria'] }),
        cache.invalidateQueries({ queryKey: ['reserve-history'] })]);
    },
  });
  const profiles = catalog.data?.profiles ?? [];
  const error = criteria.error || catalog.error || query.error || logs.error || save.error;
  return <Space direction="vertical" style={{ width: '100%' }}>
    <Card title="Кадровый резерв">
      {error && <Alert type="error" message={error.message} />}
      <Space wrap>
        <Select aria-label="Целевой профиль" placeholder="Целевой профиль" style={{ minWidth: 260 }} value={profile || undefined}
          options={profiles.filter(p => criteria.data?.some(c => c.profile_id === p.id)).map(p => ({ label: p.name, value: p.id }))}
          onChange={id => { setCursor(''); setHistory(undefined); setProfile(id); }} />
        {canConfigure && <Button onClick={() => setCriterion(criteria.data?.find(c => c.profile_id === profile) ??
          { profile_id: '', profile_version: 1, revision: 0, max_gap: 0, min_results: 0, active: true })}>Настроить критерии</Button>}
      </Space>
    </Card>
    {profile && <Card title="Кандидаты" extra={query.data && <span>Версия профиля {query.data.criteria.profile_version}</span>}>
      <Table<Candidate> rowKey="id" dataSource={query.data?.items} loading={query.isPending} pagination={false}
        locale={{ emptyText: 'В доступной области кандидатов нет' }}
        expandable={{ expandedRowRender: row => <ul>{row.items.map(item => <li key={item.competency_id}>
          {item.name} · требуется {item.required} · {item.final === null ? 'нет Final' : 'Final ' + item.final}
        </li>)}</ul> }}
        columns={[
          { title: 'Сотрудник', dataIndex: 'name' },
          { title: 'Предварительный отбор', render: (_, row) => states[row.screening] },
          { title: 'Основания', render: (_, row) => <>Дефицит {row.gap} · без Final {row.missing}<br/>ИПР {row.plans} · тесты {row.tests} · курсы {row.courses}</> },
          { title: 'Резерв', render: (_, row) => row.included ? 'Включён' : 'Не включён' },
          { title: 'Действия', render: (_, row) => <Space wrap>
            {row.manager_recommended && <span>Рекомендован руководителем</span>}
            {row.can_recommend && <Button onClick={() => { save.reset(); setAction({ row, command: crypto.randomUUID() }); }}>Рекомендовать</Button>}
            {row.can_decide && (row.active || row.included) && <Button onClick={() => { save.reset(); setAction({ row, included: !row.included, command: crypto.randomUUID() }); }}>
              {row.included ? 'Исключить' : 'Включить'}
            </Button>}
            <Button onClick={() => setHistory(row)}>История</Button>
          </Space> },
        ]} />
      <Space>
        {cursor && <Button onClick={() => setCursor('')}>К началу</Button>}
        {query.data?.next && <Button onClick={() => setCursor(query.data!.next)}>Далее</Button>}
      </Space>
    </Card>}
    <Modal open={!!criterion} destroyOnHidden title="Критерии предварительного отбора" footer={null} onCancel={() => setCriterion(undefined)}>
      {criterion && <Form<Criterion> layout="vertical" initialValues={criterion} onFinish={values => {
        const existing = criteria.data?.find(c => c.profile_id === values.profile_id);
        save.mutate({ path: root + '/criteria/' + values.profile_id, method: 'PUT', payload: {
          profile_version: values.profile_version, expected_revision: existing?.revision ?? 0,
          max_gap: values.max_gap, min_results: values.min_results, active: values.active,
        } });
      }}>
        <Form.Item label="Целевой профиль" name="profile_id" rules={required}>
          <Select options={profiles.map(p => ({ label: p.name, value: p.id }))} />
        </Form.Item>
        <Form.Item label="Версия требований" name="profile_version" rules={required}><InputNumber min={1} /></Form.Item>
        <Form.Item label="Максимальная сумма дефицитов" name="max_gap" rules={required}><InputNumber min={0} max={1000} /></Form.Item>
        <Form.Item label="Минимум подтверждённых результатов развития" name="min_results" rules={required}><InputNumber min={0} max={1000} /></Form.Item>
        <Form.Item name="active" valuePropName="checked"><Checkbox>Включить предварительный отбор</Checkbox></Form.Item>
        {save.error && <Alert type="error" message={save.error.message} />}
        <Button htmlType="submit" type="primary" loading={save.isPending}>Сохранить критерии</Button>
      </Form>}
    </Modal>
    <Modal open={!!action} destroyOnHidden title={action?.included === undefined ? 'Рекомендация руководителя' : action.included ? 'Включение в резерв' : 'Исключение из резерва'}
      footer={null} onCancel={() => setAction(undefined)}>
      {action && query.data && <Form<{reason: string}> layout="vertical" onFinish={values => save.mutate({
        method: 'POST', path: personPath(action.row.id) + (action.included === undefined ? '/recommend' : '/decide'),
        payload: { command_id: action.command, profile_version: query.data!.criteria.profile_version,
          expected_revision: action.included === undefined ? 0 : action.row.decision_revision, included: action.included, reason: values.reason },
      })}>
        <Form.Item label="Основание" name="reason" rules={required}><Input.TextArea maxLength={2000} /></Form.Item>
        {save.error && <Alert type="error" message={save.error.message} />}
        <Button htmlType="submit" type="primary" loading={save.isPending}>Сохранить</Button>
      </Form>}
    </Modal>
    <Modal open={!!history} title="История резерва" footer={null} onCancel={() => setHistory(undefined)}>
      <Table<LogEntry> rowKey="command_id" loading={logs.isPending} dataSource={logs.data && [...logs.data.decisions, ...logs.data.recommendations]}
        columns={[
          { title: 'Событие', render: (_, row) => row.included === undefined ? 'Рекомендация' : row.included ? 'Включение' : 'Исключение' },
          { title: 'Когда', render: (_, row) => date(row.created_at) },
          { title: 'Основание', dataIndex: 'reason' }, { title: 'Автор', dataIndex: 'author_id' },
          { title: 'Версия', dataIndex: 'profile_version' },
        ]} />
    </Modal>
  </Space>;
}
