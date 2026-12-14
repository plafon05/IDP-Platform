import { positionLabel, type Position } from './organizationTypes';
import { catalogKey, catalogPath, type Catalog } from '../talent/api';
import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Alert, Button, Card, Descriptions, Form, Input, Select, Space, Table, Typography } from 'antd';

type Request = <T>(path: string, body?: unknown) => Promise<T>;
type Review = {
  record_id: string;
  external_id: string;
  status: 'conflict' | 'difference';
  payload: {
    target: 'EMPLOYEE' | 'ORGANIZATION';
    name: string; email?: string; department_id?: string; manager_id?: string; parent_department_id?: string | null;
    position_code?: string; qualification_code?: string;
  };
  detail: Record<string, unknown>;
};
type Status = {
  source: string; enabled: boolean; issuer: string;
  state: { attempted_at: string; successful_at: string | null; operation_id: string; error_code: string | null; running: boolean } | null;
  records: Review[]; total: number; policies: Record<string, 'HRIS' | 'LOCAL'>;
};
type Action = {
  action: string; record_id?: string; group?: string; owner?: string;
  external_id?: string; internal_id?: string; position_id?: string; position_code?: string; qualification_code?: string;
};
const groups = [
  { value: 'name', label: 'ФИО' }, { value: 'organization', label: 'Оргструктура и руководители' },
  { value: 'position', label: 'Должность и профиль' }, { value: 'employment', label: 'Статус трудоустройства' },
];
const reasons: Record<string, string> = {
  EMPLOYEE_MAPPING_REQUIRED: 'Укажите существующего сотрудника или подтвердите создание',
  DEPARTMENT_MAPPING_REQUIRED: 'Сопоставьте подразделение или подтвердите его создание',
  MANAGER_MAPPING_REQUIRED: 'Сопоставьте руководителя',
  POSITION_PROFILE_REQUIRED: 'Сопоставьте должность и квалификацию с профилем',
  HIRE_REVIEW_REQUIRED: 'Проверьте факт нового приёма и источник статуса трудоустройства',
  HIRE_KEY_REUSED: 'HRIS повторно использовала идентификатор прежнего приёма',
  NEW_HIRE_DATA_REQUIRED: 'Для создания требуется действующий приём и кадровый email',
  EMAIL_ALREADY_USED: 'Email уже привязан к аккаунту. Проверьте, можно ли сопоставить существующего сотрудника',
  DEPARTMENT_PARENT_MAPPING_REQUIRED: 'Ожидается сопоставление вышестоящего подразделения',
  DEPARTMENT_CYCLE: 'Связь образует цикл в оргструктуре',
  MANAGER_CYCLE: 'Назначение руководителя образует цикл',
  HRIS_TIMEOUT: 'HRIS не ответила вовремя',
  HRIS_STORAGE: 'Ошибка сохранения кадровых данных',
  HRIS_UNAVAILABLE: 'HRIS недоступна',
  HRIS_INVALID_PAGE: 'Ответ HRIS не соответствует контракту страницы',
  HRIS_INVALID_RECORD: 'Кадровая запись не соответствует контракту',
};
const fieldLabels: Record<string, string> = {
  name: 'Название подразделения', parent_id: 'Вышестоящее подразделение', full_name: 'ФИО', department_id: 'Подразделение',
  manager_id: 'Руководитель', position: 'Должность', position_profile_id: 'Профиль должности',
  employment: 'Трудоустройство', email: 'Электронная почта',
};
const display = (value: unknown) => value == null ? '—' : typeof value === 'boolean' ? (value ? 'да' : 'нет') : String(value);
const date = (value?: string | null) => value ? new Date(value).toLocaleString('ru-RU') : '—';

export function Integrations({ request }: { request: Request }) {
  const client = useQueryClient();
  const [page, setPage] = useState(1);
  const [form] = Form.useForm();
  const selected = Form.useWatch('action', form);
  const positions = useQuery({ queryKey: ['positions'], queryFn: () => request<Position[]>('/positions'), enabled: selected === 'map-position' });
  const catalog = useQuery({ queryKey: catalogKey, queryFn: () => request<Catalog>(catalogPath), enabled: selected === 'map-position' });
  const status = useQuery({
    queryKey: ['integrations', page],
    queryFn: () => request<Status>('/integrations?offset=' + (page - 1) * 20),
    refetchInterval: 5000,
  });
  const mutation = useMutation({
    mutationFn: (values: Action) => request<{ status: string }>('/integrations/actions', values),
    onSuccess: async () => {
      await Promise.all([client.invalidateQueries({ queryKey: ['integrations'] }), client.invalidateQueries({ queryKey: ['employees'] }), client.invalidateQueries({ queryKey: ['departments'] })]);
    },
  });
  const data = status.data;
  const state = data?.state;
  const mappingOptions = [
    { value: 'bind-employee', label: 'Сотрудник HRIS' }, { value: 'bind-department', label: 'Подразделение HRIS' },
    { value: 'map-position', label: 'Должность и квалификация HRIS' },
    ...(data?.issuer ? [{ value: 'bind-iam', label: 'Привязать аккаунт IAM' }, { value: 'unbind-iam', label: 'Отозвать привязку IAM' }] : []),
  ];
  return <Space direction="vertical" style={{ width: '100%' }}>
    <Card title="Кадровая синхронизация" loading={status.isPending}>
      {status.error && <Alert type="error" message={status.error.message} />}
      {data && <Descriptions column={2} size="small" items={[
        { key: 'source', label: 'Источник', children: data.enabled ? data.source : 'HRIS отключена' },
        { key: 'attempt', label: 'Последняя попытка', children: date(state?.attempted_at) },
        { key: 'success', label: 'Последний успешный цикл', children: date(state?.successful_at) },
        { key: 'operation', label: 'ID операции', children: state?.operation_id ?? '—' },
        { key: 'state', label: 'Состояние', children: state?.running ? 'Выполняется' : state?.error_code ? reasons[state.error_code] ?? state.error_code : '—' },
      ]} />}
      <Button disabled={!data?.enabled} loading={mutation.isPending} onClick={() => mutation.mutate({ action: 'sync' })}>
        {state?.error_code ? 'Повторить синхронизацию' : 'Запустить синхронизацию'}
      </Button>
    </Card>
    {mutation.error && <Alert type="error" showIcon message={mutation.error.message} />}
    {mutation.isSuccess && <Alert type={['conflict', 'difference'].includes(mutation.data.status) ? 'warning' : 'success'}
      message={['conflict', 'difference'].includes(mutation.data.status) ? 'Запись по-прежнему требует разбора' : 'Операция принята'} />}
    {data && <>
      <Card title="Приоритет кадровых источников">
        <Space wrap>{groups.map(group => <div key={group.value}>
          <Typography.Text>{group.label}</Typography.Text><br />
          <Select aria-label={group.label} value={data.policies[group.value] ?? 'LOCAL'}
            disabled={mutation.isPending} style={{ minWidth: 150 }}
            options={[{ value: 'LOCAL', label: 'IDP Platform' }, { value: 'HRIS', label: 'HRIS' }]}
            onChange={owner => mutation.mutate({ action: 'policy', group: group.value, owner })} />
        </div>)}</Space>
      </Card>
      <Card title="Сопоставления">
        {data.issuer && <Typography.Paragraph>IAM {data.issuer}</Typography.Paragraph>}
        <Form form={form} layout="vertical" preserve={false} onFinish={(values: Action) => mutation.mutate(values)}>
          <Form.Item name="action" label="Тип сопоставления" rules={[{ required: true }]}><Select options={mappingOptions} onChange={() => form.setFieldValue('internal_id', undefined)} /></Form.Item>
          {selected && <>
            {selected === 'map-position' ? <>
              <Form.Item name="position_code" label="Код должности HRIS" rules={[{ required: true }]}><Input maxLength={200} /></Form.Item>
              <Form.Item name="qualification_code" label="Код квалификации HRIS"><Input maxLength={255} /></Form.Item>
            </> : <Form.Item name="external_id" label={selected.endsWith('iam') ? 'Subject из IAM' : 'Внешний идентификатор HRIS'} rules={[{ required: true }]}><Input maxLength={255} /></Form.Item>}
            {selected === 'map-position' && <Form.Item name="position_id" label="Кадровая должность" rules={[{ required: true }]}>
              <Select showSearch optionFilterProp="label" loading={positions.isFetching}
                options={positions.data?.map(position => ({ value: position.id, label: positionLabel(position) }))} />
            </Form.Item>}
            <Form.Item name="internal_id" label={selected === 'map-position' ? 'Профиль должности Talent' : selected === 'bind-department' ? 'UUID подразделения' : 'UUID сотрудника'} rules={[{ required: true }]}>
              {selected === 'map-position' ? <Select showSearch optionFilterProp="label" loading={catalog.isFetching}
                options={catalog.data?.profiles.map(profile => ({ value: profile.id, label: profile.name }))} /> : <Input maxLength={36} />}
            </Form.Item>
            {selected === 'map-position' && (catalog.error || positions.error) && <Alert type="error" message={(catalog.error || positions.error)?.message} />}
            <Button htmlType="submit" loading={mutation.isPending}>{selected === 'unbind-iam' ? 'Отозвать привязку' : 'Сохранить сопоставление'}</Button>
          </>}
        </Form>
      </Card>
      <Card title="Кадровые записи на разбор">
        <Table<Review> rowKey="record_id" dataSource={data.records} pagination={{ current: page, pageSize: 20, total: data.total, onChange: setPage }}
          locale={{ emptyText: 'Записей на разбор нет' }} columns={[
            { title: 'Запись HRIS', render: (_, row) => <Space direction="vertical" size={0}>
              <span>{row.payload.name}</span><Typography.Text copyable>{row.external_id}</Typography.Text>
              {row.payload.department_id && <small>Подразделение {row.payload.department_id}</small>}
              {row.payload.parent_department_id !== undefined && <small>Родитель HRIS: {row.payload.parent_department_id ?? 'корневое подразделение'}</small>}
              {row.payload.manager_id && <small>Руководитель {row.payload.manager_id}</small>}
              {row.payload.position_code && <small>Должность {row.payload.position_code} {row.payload.qualification_code}</small>}
            </Space> },
            { title: 'Расхождение', render: (_, row) => row.status === 'conflict'
              ? reasons[String(row.detail.code)] ?? display(row.detail.code)
              : Object.entries(row.detail).map(([field, value]) => {
                const change = value as { local: unknown; external: unknown; owner: string };
                return <div key={field}>{fieldLabels[field] ?? field} · IDP {display(change.local)} · HRIS {display(change.external)} · приоритет {change.owner}</div>;
              }) },
            { title: 'Действия', render: (_, row) => <Space wrap>
              <Button disabled={mutation.isPending} onClick={() => mutation.mutate({ action: 'retry-record', record_id: row.record_id })}>Применить повторно</Button>
              {['EMPLOYEE_MAPPING_REQUIRED', 'DEPARTMENT_MAPPING_REQUIRED'].includes(String(row.detail.code)) &&
                (row.payload.target === 'ORGANIZATION' || row.detail.code === 'EMPLOYEE_MAPPING_REQUIRED') &&
                <Button disabled={mutation.isPending} onClick={() => mutation.mutate({ action: 'create-record', record_id: row.record_id })}>Создать новую запись</Button>}
              {row.status === 'difference' && <Button disabled={mutation.isPending} onClick={() => mutation.mutate({ action: 'accept-local', record_id: row.record_id })}>Подтвердить приоритет</Button>}
            </Space> },
          ]} />
      </Card>
    </>}
  </Space>;
}
