import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Alert, Button, Card, Form, Input, Select, Space, Table, Typography } from 'antd';
import { required, type Request } from '../talent/api';

import type { Department, Position } from './organizationTypes';

function ErrorNotice({ error }: { error: Error | null }) {
  return error && <Alert type="error" showIcon message={error.message} />;
}

export function Departments({ request, canManage }: { request: Request; canManage: boolean }) {
  type Fields = { name: string; parent_id?: string | null };
  const client = useQueryClient();
  const list = useQuery({ queryKey: ['departments'], queryFn: () => request<Department[]>('/departments') });
  const [form] = Form.useForm<Fields>();
  const [editing, setEditing] = useState<Department>();
  const save = useMutation({
    mutationFn: (fields: Fields) => request(editing ? '/departments/' + editing.id : '/departments',
      { ...fields, parent_id: fields.parent_id || null, revision: editing?.revision }, editing ? 'PUT' : 'POST'),
    onSuccess: async () => {
      setEditing(undefined);
      form.resetFields();
      await client.invalidateQueries({ queryKey: ['departments'] });
    },
  });
  return <Card title="Оргструктура">
    {!canManage && <Typography.Paragraph>Область HR охватывает только назначенное подразделение. Дочерние подразделения в неё не входят.</Typography.Paragraph>}
    {canManage && <Form form={form} layout="vertical" onFinish={values => save.mutate(values)}>
      <Form.Item name="name" label="Название подразделения" rules={required}><Input maxLength={200} /></Form.Item>
      <Form.Item name="parent_id" label="Вышестоящее подразделение">
        <Select allowClear showSearch optionFilterProp="label" options={list.data?.filter(row => row.id !== editing?.id).map(row => ({ value: row.id, label: row.name }))} />
      </Form.Item>
      <Space>
        <Button htmlType="submit" loading={save.isPending}>{editing ? 'Сохранить подразделение' : 'Создать подразделение'}</Button>
        {editing && <Button onClick={() => { setEditing(undefined); form.resetFields(); save.reset(); }}>Отмена</Button>}
      </Space>
    </Form>}
    <ErrorNotice error={save.error || list.error} />
    <Table<Department> rowKey="id" loading={list.isPending} dataSource={list.data} locale={{ emptyText: 'Подразделений нет' }}
      columns={[
        { title: 'Подразделение', dataIndex: 'name', render: (name: string, row) => canManage ? <Space>{name}<Typography.Text copyable type="secondary">{row.id}</Typography.Text></Space> : name },
        ...(canManage ? [
          { title: 'Вышестоящее подразделение', render: (_: unknown, row: Department) => list.data?.find(parent => parent.id === row.parent_id)?.name ?? 'Корневое' },
          { title: 'Действия', render: (_: unknown, row: Department) => <Button onClick={() => { setEditing(row); form.setFieldsValue(row); save.reset(); }}>Изменить</Button> },
        ] : []),
      ]} />
  </Card>;
}

export function Positions({ request, canManage }: { request: Request; canManage: boolean }) {
  type Fields = { name: string; qualification?: string | null };
  const client = useQueryClient();
  const list = useQuery({ queryKey: ['positions'], queryFn: () => request<Position[]>('/positions') });
  const [form] = Form.useForm<Fields>();
  const [editing, setEditing] = useState<Position>();
  const save = useMutation({
    mutationFn: (fields: Fields) => request(editing ? '/positions/' + editing.id : '/positions',
      { ...fields, revision: editing?.revision }, editing ? 'PUT' : 'POST'),
    onSuccess: async () => {
      setEditing(undefined);
      form.resetFields();
      await Promise.all([client.invalidateQueries({ queryKey: ['positions'] }), client.invalidateQueries({ queryKey: ['employees'] }),
        client.invalidateQueries({ queryKey: ['talent'] })]);
    },
  });
  return <Card title="Кадровые должности">
    {canManage && <Form form={form} layout="vertical" onFinish={values => save.mutate(values)}>
      <Form.Item name="name" label="Название должности" rules={required}><Input maxLength={200} /></Form.Item>
      <Form.Item name="qualification" label="Квалификационный уровень"><Input maxLength={255} /></Form.Item>
      <Space>
        <Button htmlType="submit" loading={save.isPending}>{editing ? 'Сохранить должность' : 'Создать должность'}</Button>
        {editing && <Button onClick={() => { setEditing(undefined); form.resetFields(); save.reset(); }}>Отмена</Button>}
      </Space>
    </Form>}
    <ErrorNotice error={save.error || list.error} />
    <Table<Position> rowKey="id" loading={list.isPending} dataSource={list.data} locale={{ emptyText: 'Должностей нет' }}
      columns={[
        { title: 'Должность', dataIndex: 'name' },
        { title: 'Квалификационный уровень', dataIndex: 'qualification', render: (value: string | null) => value || '—' },
        ...(canManage ? [{ title: 'Действия', render: (_: unknown, row: Position) => <Button onClick={() => { setEditing(row); form.setFieldsValue(row); save.reset(); }}>Изменить</Button> }] : []),
      ]} />
  </Card>;
}
