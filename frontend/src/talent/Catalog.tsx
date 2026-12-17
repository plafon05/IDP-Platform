import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Alert, Button, Card, Collapse, Form, Input, Select, Space, Spin, Table, Tabs, Typography } from 'antd';
import { catalogKey, catalogPath, required, talentPath, type Catalog as CatalogData, type Competency, type PositionProfile, type ProfileRef, type ProfileVersion, type Request, type Requirement, type Transition } from './api';

export function TalentError({ error }: { error: unknown }) {
  return error ? <Alert type="error" showIcon message={error instanceof Error ? error.message : 'Не удалось загрузить данные'} /> : null;
}

type Command = { path: string; body?: unknown; method?: string };
function useCatalogCommand(request: Request, onSuccess?: () => void) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ path, body, method }: Command) => request(talentPath + path, body, method),
    onSuccess: async () => {
      onSuccess?.();
      await client.invalidateQueries({ queryKey: ['talent'] });
    },
  });
}

function Groups({ catalog, request }: { catalog: CatalogData; request: Request }) {
  const [form] = Form.useForm<{ name: string }>();
  const [group, setGroup] = useState<string | null>(null);
  const save = useCatalogCommand(request, () => { form.resetFields(); setGroup(null); });
  return <Card title="Группы компетенций">
    {catalog.can_manage && <Form form={form} layout="inline" onFinish={body => save.mutate({
      path: group ? '/groups/' + group : '/groups', body, method: group ? 'PUT' : 'POST',
    })}>
      <Form.Item name="name" label="Название группы" rules={required}><Input maxLength={200} /></Form.Item>
      <Space><Button htmlType="submit" loading={save.isPending}>{group ? 'Сохранить группу' : 'Добавить группу'}</Button>
        {group && <Button onClick={() => { setGroup(null); form.resetFields(); save.reset(); }}>Отмена</Button>}</Space>
    </Form>}
    <TalentError error={save.error} />
    <Table rowKey="id" size="small" dataSource={catalog.groups} locale={{ emptyText: 'Групп пока нет' }} columns={[
      { title: 'Группа', dataIndex: 'name' },
      ...(catalog.can_manage ? [{ title: 'Действия', render: (_: unknown, row: CatalogData['groups'][number]) => <Button onClick={() => { setGroup(row.id); form.setFieldsValue({ name: row.name }); save.reset(); }}>Изменить</Button> }] : []),
    ]} />
  </Card>;
}

type CompetencyForm = { group_id: string; name: string; description?: string; levels: string[] };
function Competencies({ catalog, request }: { catalog: CatalogData; request: Request }) {
  const [form] = Form.useForm<CompetencyForm>();
  const [editing, setEditing] = useState<Competency | null>(null);
  const [open, setOpen] = useState(false);
  const save = useCatalogCommand(request, () => { setOpen(false); form.resetFields(); });
  const group = new Map(catalog.groups.map(item => [item.id, item.name]));
  return <Card title="Компетенции и шкалы">
    {catalog.can_manage && <Button disabled={catalog.groups.length === 0} onClick={() => { form.resetFields(); setEditing(null); setOpen(true); save.reset(); }}>Добавить компетенцию</Button>}
    {catalog.can_manage && !catalog.groups.length && <Typography.Paragraph>Сначала добавьте группу компетенций.</Typography.Paragraph>}
    {open && <Form form={form} layout="vertical" initialValues={{ levels: ['', ''] }} onFinish={values => {
      const body = { group_id: values.group_id, name: values.name, description: values.description ?? '' };
      save.mutate(editing
        ? { path: '/competencies/' + editing.id, body: { ...body, revision: editing.revision }, method: 'PUT' }
        : { path: '/competencies', body: { ...body, levels: values.levels } });
    }}>
      <Form.Item name="group_id" label="Группа" rules={required}><Select options={catalog.groups.map(item => ({ value: item.id, label: item.name }))} /></Form.Item>
      <Form.Item name="name" label="Название компетенции" rules={required}><Input maxLength={200} /></Form.Item>
      <Form.Item name="description" label="Описание"><Input.TextArea maxLength={2000} /></Form.Item>
      {!editing && <Form.List name="levels">{(fields, { add, remove }) => <>
        {fields.map((field, index) => <Space key={field.key} align="baseline" wrap>
          <Form.Item name={field.name} label={`Описание уровня ${index + 1}`} rules={required}><Input maxLength={1000} /></Form.Item>
          {index === fields.length - 1 && fields.length > 2 && <Button onClick={() => remove(index)}>Убрать уровень</Button>}
        </Space>)}
        <Form.Item><Button disabled={fields.length >= 20} onClick={() => add('')}>Добавить уровень</Button></Form.Item>
      </>}</Form.List>}
      <Space><Button type="primary" htmlType="submit" loading={save.isPending}>Сохранить компетенцию</Button><Button onClick={() => setOpen(false)}>Отмена</Button></Space>
    </Form>}
    <TalentError error={save.error} />
    <Table<Competency> rowKey="id" size="small" dataSource={catalog.competencies} locale={{ emptyText: 'Компетенций пока нет' }} columns={[
      { title: 'Компетенция', dataIndex: 'name' },
      { title: 'Группа', render: (_, row) => group.get(row.group_id) },
      { title: 'Описание', dataIndex: 'description' },
      { title: 'Шкала', render: (_, row) => <ol>{row.levels.map(level => <li key={level.level}>{level.description}</li>)}</ol> },
      ...(catalog.can_manage ? [{ title: 'Действия', render: (_: unknown, row: Competency) => <Button onClick={() => {
        form.resetFields(); form.setFieldsValue({ group_id: row.group_id, name: row.name, description: row.description }); setEditing(row); setOpen(true); save.reset();
      }}>Изменить</Button> }] : []),
    ]} />
  </Card>;
}

function RequirementFields({ competencies }: { competencies: Competency[] }) {
  const form = Form.useFormInstance();
  const requirements = Form.useWatch<Requirement[]>('requirements', form) ?? [];
  return <Form.List name="requirements">{(fields, { add, remove }) => <>
    {fields.map((field, index) => {
      const competency = competencies.find(item => item.id === requirements[field.name]?.competency_id);
      const selected = new Set(requirements.filter((_, item) => item !== index).map(item => item?.competency_id));
      return <Space key={field.key} wrap align="baseline">
        <Form.Item name={[field.name, 'competency_id']} label="Компетенция" rules={required}>
          <Select style={{ minWidth: 220 }} showSearch optionFilterProp="label"
            onChange={() => form.setFieldValue(['requirements', field.name, 'level'], undefined)}
            options={competencies.filter(item => !selected.has(item.id)).map(item => ({ value: item.id, label: item.name }))} />
        </Form.Item>
        <Form.Item name={[field.name, 'level']} label="Требуемый уровень" rules={required}>
          <Select style={{ minWidth: 220 }} disabled={!competency} options={competency?.levels.map(level => ({ value: level.level, label: `${level.level} · ${level.description}` }))} />
        </Form.Item>
        <Button disabled={fields.length === 1} onClick={() => remove(index)}>Убрать требование</Button>
      </Space>;
    })}
    <Form.Item><Button disabled={fields.length >= Math.min(200, competencies.length)} onClick={() => add({})}>Добавить требование</Button></Form.Item>
  </>}</Form.List>;
}

type ProfileForm = { name?: string; requirements: Requirement[] };
function Profiles({ catalog, request }: { catalog: CatalogData; request: Request }) {
  const [profileID, setProfileID] = useState<string>();
  const [version, setVersion] = useState<number>();
  const [editor, setEditor] = useState<PositionProfile | 'new' | null>(null);
  const [form] = Form.useForm<ProfileForm>();
  const profile = catalog.profiles.find(item => item.id === profileID);
  const versions = useQuery({
    queryKey: ['talent', 'versions', profileID], enabled: !!profileID,
    queryFn: () => request<ProfileRef[]>('/talent/position-profiles/' + profileID + '/versions'),
  });
  const selectedVersion = version ?? profile?.version;
  const detail = useQuery({
    queryKey: ['talent', 'version', profileID, selectedVersion], enabled: !!profileID && !!selectedVersion,
    queryFn: () => request<ProfileVersion>('/talent/position-profiles/' + profileID + '/versions/' + selectedVersion),
  });
  const save = useCatalogCommand(request, () => { setEditor(null); setVersion(undefined); form.resetFields(); });
  const names = new Map(catalog.competencies.map(item => [item.id, item.name]));
  return <Card title="Профили должностей">
    <Space wrap>
      <Select placeholder="Профиль должности" aria-label="Профиль должности" style={{ minWidth: 240 }} value={profileID}
        options={catalog.profiles.map(item => ({ value: item.id, label: item.name }))} onChange={id => { setProfileID(id); setVersion(undefined); setEditor(null); }} />
      {profile && <Select aria-label="Версия профиля" value={selectedVersion} onChange={setVersion}
        options={versions.data?.map(item => ({ value: item.version, label: `Версия ${item.version}` }))} />}
      {catalog.can_manage && <Button disabled={!catalog.competencies.length} onClick={() => { form.resetFields(); setEditor('new'); save.reset(); }}>Создать профиль</Button>}
      {catalog.can_manage && profile && detail.data && selectedVersion === profile.version && <Button onClick={() => {
        form.resetFields(); form.setFieldsValue({ requirements: detail.data.requirements }); setEditor(profile); save.reset();
      }}>Новая версия</Button>}
    </Space>
    {!catalog.profiles.length && <Typography.Paragraph>Профилей должностей пока нет.</Typography.Paragraph>}
    <TalentError error={versions.error || detail.error || save.error} />
    {editor && <Form form={form} layout="vertical" initialValues={{ requirements: [{}] }} onFinish={values => {
      save.mutate(editor === 'new'
        ? { path: '/position-profiles', body: values }
        : { path: '/position-profiles/' + editor.id + '/versions', body: { requirements: values.requirements, base_version: editor.version } });
    }}>
      {editor === 'new' ? <Form.Item label="Название профиля" name="name" rules={required}><Input maxLength={200} /></Form.Item>
        : <Typography.Paragraph>{editor.name} · новая версия</Typography.Paragraph>}
      <RequirementFields competencies={catalog.competencies} />
      <Space><Button htmlType="submit" type="primary" loading={save.isPending}>Опубликовать требования</Button><Button onClick={() => setEditor(null)}>Отмена</Button></Space>
    </Form>}
    {profile && <Table<Requirement> rowKey="competency_id" size="small" loading={detail.isFetching} dataSource={detail.data?.requirements}
      locale={{ emptyText: 'Требований нет' }} columns={[
        { title: 'Компетенция', render: (_, row) => names.get(row.competency_id) },
        { title: 'Требуемый уровень', dataIndex: 'level' },
      ]} />}
  </Card>;
}

function Transitions({ catalog, request }: { catalog: CatalogData; request: Request }) {
  const [form] = Form.useForm<Transition>();
  const from = Form.useWatch('from_profile_id', form);
  const save = useCatalogCommand(request, () => form.resetFields());
  const names = new Map(catalog.profiles.map(item => [item.id, item.name]));
  return <Card title="Карьерные маршруты">
    {catalog.can_manage && <Form form={form} layout="vertical" onFinish={values => save.mutate({
      path: '/transitions/' + values.from_profile_id + '/' + values.to_profile_id, method: 'PUT', body: { description: values.description },
    })}>
      <Form.Item name="from_profile_id" label="Исходный профиль" rules={required}>
        <Select options={catalog.profiles.map(item => ({ value: item.id, label: item.name }))} onChange={() => form.setFieldValue('to_profile_id', undefined)} />
      </Form.Item>
      <Form.Item name="to_profile_id" label="Целевой профиль" rules={required}>
        <Select disabled={!from} options={catalog.profiles.filter(item => item.id !== from).map(item => ({ value: item.id, label: item.name }))} />
      </Form.Item>
      <Form.Item name="description" label="Условия перехода" rules={required}><Input.TextArea maxLength={1000} /></Form.Item>
      <Button htmlType="submit" loading={save.isPending}>Сохранить маршрут</Button>
    </Form>}
    <TalentError error={save.error} />
    <Table<Transition> rowKey={row => row.from_profile_id + row.to_profile_id} size="small" dataSource={catalog.transitions}
      locale={{ emptyText: 'Маршрутов пока нет' }} columns={[
        { title: 'Из профиля', render: (_, row) => names.get(row.from_profile_id) },
        { title: 'В профиль', render: (_, row) => names.get(row.to_profile_id) },
        { title: 'Условия перехода', dataIndex: 'description' },
        ...(catalog.can_manage ? [{ title: 'Действия', render: (_: unknown, row: Transition) => <Space wrap>
          <Button onClick={() => form.setFieldsValue(row)}>Изменить</Button>
          <Button danger loading={save.isPending} onClick={() => save.mutate({
            path: '/transitions/' + row.from_profile_id + '/' + row.to_profile_id, method: 'DELETE',
          })}>Удалить маршрут</Button>
        </Space> }] : []),
      ]} />
  </Card>;
}

export function TalentCatalog({ request, tab = 'competencies' }: { request: Request; tab?: string }) {
  const catalog = useQuery({ queryKey: catalogKey, queryFn: () => request<CatalogData>(catalogPath) });
  if (catalog.isPending) return <Spin tip="Загрузка справочника"><div style={{ minHeight: 80 }} /></Spin>;
  if (catalog.isError) return <TalentError error={catalog.error} />;
  const props = { catalog: catalog.data, request };
  return <Tabs defaultActiveKey={tab} items={[
    { key: 'competencies', label: 'Компетенции', children: <Space direction="vertical" style={{ width: '100%' }}>
      <Collapse items={[{ key: 'groups', label: 'Группы компетенций', children: <Groups {...props} /> }]} />
      <Competencies {...props} />
    </Space> },
    { key: 'profiles', label: 'Профили должностей', children: <Profiles {...props} /> },
    { key: 'transitions', label: 'Карьерные маршруты', children: <Transitions {...props} /> },
  ]} />;
}
