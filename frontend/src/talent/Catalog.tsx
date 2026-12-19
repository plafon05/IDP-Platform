import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Alert, Button, Card, Empty, Form, Input, Modal, Select, Space, Spin, Table, Tabs, Tag, Typography } from 'antd';
import { Link, useSearchParams } from 'react-router-dom';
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

type CompetencyForm = { group_id: string; name: string; description?: string; levels: {description:string;name:string}[] };
function Competencies({ catalog, request }: { catalog: CatalogData; request: Request }) {
  const [form] = Form.useForm<CompetencyForm>();
  const [editing, setEditing] = useState<Competency | null>(null);
  const [open, setOpen] = useState(false);
  const save = useCatalogCommand(request, () => { setOpen(false); form.resetFields(); });
  const [params] = useSearchParams();
  const [search, setSearch] = useState('');
  const [groupFilter, setGroupFilter] = useState<string>();
  const group = new Map(catalog.groups.map(item => [item.id, item.name]));
  const selected = catalog.competencies.find(item => item.id === params.get('competency'));
  const items = catalog.competencies.filter(item => (!groupFilter || item.group_id === groupFilter)
    && item.name.toLocaleLowerCase('ru').includes(search.trim().toLocaleLowerCase('ru')));
  function edit(row?: Competency) {
    form.resetFields();
    if (row) form.setFieldsValue({group_id:row.group_id,name:row.name,description:row.description,
      levels:row.levels.map(level=>({description:level.description,name:level.name || ''}))});
    setEditing(row ?? null); setOpen(true); save.reset();
  }
  return <div className="catalog-grid">
    <Card title="Каталог" extra={catalog.can_manage && <Button type="primary" disabled={!catalog.groups.length} onClick={() => edit()}>Добавить компетенцию</Button>}>
      {catalog.can_manage && !catalog.groups.length && <Alert message="Сначала добавьте группу компетенций." type="info" />}
      <div className="toolbar">
        <Input.Search className="directory-search" aria-label="Поиск компетенции" placeholder="Название компетенции" allowClear onSearch={setSearch} />
        <Select aria-label="Группа компетенций" placeholder="Все группы" allowClear onChange={setGroupFilter}
          style={{minWidth: 145}} options={catalog.groups.map(item => ({value:item.id,label:item.name}))} />
      </div>
      <Table<Competency> rowKey="id" dataSource={items} pagination={{pageSize:10}} locale={{emptyText:'Компетенций пока нет'}} columns={[
        {title:'Компетенция',render:(_,row)=><Link aria-current={row.id===selected?.id ? 'true' : undefined} to={'?competency='+row.id}>{row.name}</Link>},
        {title:'Группа',render:(_,row)=>group.get(row.group_id)},
      ]}/>
    </Card>
    <Card title={selected?.name || 'Шкала уровней'} extra={catalog.can_manage && selected && <Button onClick={() => edit(selected)}>Изменить</Button>}>
      {selected ? <>
        <div className="status-meta"><Tag>{group.get(selected.group_id)}</Tag></div>
        {selected.description && <Typography.Paragraph>{selected.description}</Typography.Paragraph>}
        <Table rowKey="level" dataSource={selected.levels} pagination={false} size="small" columns={[
          {title:'Уровень',dataIndex:'level',width:85,render:level=><Tag color="blue">{level}</Tag>},
          {title:'Название',dataIndex:'name',render:name=>name || 'Без названия'},
          {title:'Описание',dataIndex:'description'},
        ]}/>
      </> : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={params.has('competency') ? 'Компетенция недоступна' : 'Выберите компетенцию из каталога'} />}
    </Card>
    <Modal open={open} title={editing ? 'Изменение компетенции' : 'Новая компетенция'} footer={null}
      onCancel={() => setOpen(false)} forceRender width={660}>
    <Form form={form} layout="vertical" initialValues={{ levels: [{name:'',description:''},{name:'',description:''}] }} onFinish={values => {
      const body = { group_id: values.group_id, name: values.name, description: values.description ?? '' };
      const names=values.levels?.map((level:CompetencyForm['levels'][number])=>level.name);
      save.mutate(editing
        ? { path: '/competencies/' + editing.id, body: { ...body, revision:editing.revision, level_names:editing.levels.some(level=>!level.name)?names:undefined }, method: 'PUT' }
        : { path: '/competencies', body: { ...body, levels: values.levels.map((level:CompetencyForm['levels'][number])=>level.description), level_names:names } });
    }}>
      <div className="form-grid">
        <Form.Item name="group_id" label="Группа" rules={required}><Select options={catalog.groups.map(item => ({ value: item.id, label: item.name }))} /></Form.Item>
        <Form.Item name="name" label="Название компетенции" rules={required}><Input maxLength={200} /></Form.Item>
      </div>
      <Form.Item name="description" label="Описание"><Input.TextArea maxLength={2000} /></Form.Item>
      {!editing && <Form.List name="levels">{(fields, { add, remove }) => <>
        {fields.map((field, index) => <Form.Item key={field.key} label={`Описание уровня ${index + 1}`}>
          <Form.Item name={[field.name,'name']} label={`Название уровня ${index+1}`} rules={required}><Input maxLength={200}/></Form.Item>
          <Space.Compact block>
            <Form.Item name={[field.name,'description']} noStyle rules={required}><Input.TextArea autoSize maxLength={1000} aria-label={`Описание уровня ${index + 1}`} /></Form.Item>
            {index === fields.length - 1 && fields.length > 2 && <Button onClick={() => remove(index)}>Убрать уровень</Button>}
          </Space.Compact>
        </Form.Item>)}
        <Form.Item><Button disabled={fields.length >= 20} onClick={() => add({name:'',description:''})}>Добавить уровень</Button></Form.Item>
      </>}</Form.List>}
      {editing?.levels.some(level=>!level.name) && <Form.List name="levels">{fields=>fields.map((field,index)=><Form.Item
        key={field.key} name={[field.name,'name']} label={`Название уровня ${index+1}`} extra={editing.levels[index]?.description} rules={required}>
        <Input maxLength={200} disabled={!!editing.levels[index]?.name}/>
      </Form.Item>)}</Form.List>}
      <TalentError error={save.error} />
      <Space wrap><Button type="primary" htmlType="submit" loading={save.isPending}>Сохранить компетенцию</Button><Button onClick={() => setOpen(false)}>Отмена</Button></Space>
    </Form>
    </Modal>
  </div>;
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
          <Select style={{ minWidth: 220 }} disabled={!competency} options={competency?.levels.map(level => ({ value: level.level, label: `${level.name || level.level} · ${level.description}` }))} />
        </Form.Item>
        <Button disabled={fields.length === 1} onClick={() => remove(index)}>Убрать требование</Button>
      </Space>;
    })}
    <Form.Item><Button disabled={fields.length >= Math.min(200, competencies.length)} onClick={() => add({})}>Добавить требование</Button></Form.Item>
  </>}</Form.List>;
}

type ProfileForm = { name?: string; requirements: Requirement[] };
function Profiles({ catalog, request }: { catalog: CatalogData; request: Request }) {
  const [params, setParams] = useSearchParams();
  const profileID = params.get('profile') || undefined;
  const version = Number(params.get('version')) || undefined;
  function selectProfile(id?: string, selected?: number) {
    setParams({ ...(id ? {profile:id} : {}), ...(selected ? {version:String(selected)} : {}) });
  }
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
  const save = useCatalogCommand(request, () => {
    setEditor(null); form.resetFields();
    if (version !== undefined) selectProfile(profileID);
  });
  const names = new Map(catalog.competencies.map(item => [item.id, item.name]));
  return <Card title="Профили должностей">
    <div className="toolbar">
      <Select placeholder="Профиль должности" aria-label="Профиль должности" style={{ minWidth: 240 }} value={profileID}
        options={catalog.profiles.map(item => ({ value: item.id, label: item.name }))} onChange={id => { selectProfile(id); setEditor(null); }} />
      {profile && <Select aria-label="Версия профиля" value={selectedVersion} onChange={value => selectProfile(profileID, value)}
        options={versions.data?.map(item => ({ value: item.version, label: `Версия ${item.version}` }))} />}
      {catalog.can_manage && <Button disabled={!catalog.competencies.length} onClick={() => { form.resetFields(); setEditor('new'); save.reset(); }}>Создать профиль</Button>}
      {catalog.can_manage && profile && detail.data && selectedVersion === profile.version && <Button onClick={() => {
        form.resetFields(); form.setFieldsValue({ requirements: detail.data.requirements }); setEditor(profile); save.reset();
      }}>Новая версия</Button>}
    </div>
    {profileID && !profile && <Alert type="warning" message="Профиль недоступен" />}
    {!catalog.profiles.length && <Typography.Paragraph>Профилей должностей пока нет.</Typography.Paragraph>}
    <TalentError error={versions.error || detail.error || save.error} />
    <Modal open={!!editor} title={editor==='new' ? 'Новый профиль' : 'Новая версия профиля'} width={740}
      footer={null} onCancel={() => setEditor(null)}>
    {editor && <Form form={form} layout="vertical" initialValues={{ requirements: [{}] }} onFinish={values => {
      save.mutate(editor === 'new'
        ? { path: '/position-profiles', body: values }
        : { path: '/position-profiles/' + editor.id + '/versions', body: { requirements: values.requirements, base_version: editor.version } });
    }}>
      {editor === 'new' ? <Form.Item label="Название профиля" name="name" rules={required}><Input maxLength={200} /></Form.Item>
        : <Typography.Paragraph>{editor.name} · новая версия</Typography.Paragraph>}
      <RequirementFields competencies={catalog.competencies} />
      <Space><Button htmlType="submit" type="primary" loading={save.isPending}>Опубликовать требования</Button><Button onClick={() => setEditor(null)}>Отмена</Button></Space>
    </Form>}</Modal>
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

export function TalentCatalog({ request, tab = 'competencies' }: { request: Request; tab?: 'competencies' | 'profiles' }) {
  const catalog = useQuery({ queryKey: catalogKey, queryFn: () => request<CatalogData>(catalogPath) });
  const [params, setParams] = useSearchParams();
  if (catalog.isPending) return <Spin tip="Загрузка справочника"><div style={{ minHeight: 80 }} /></Spin>;
  if (catalog.isError) return <TalentError error={catalog.error} />;
  const props = { catalog: catalog.data, request };
  const alternate = tab === 'competencies' ? 'groups' : 'transitions';
  return <Tabs activeKey={params.get('tab') === alternate ? alternate : tab} onChange={key => setParams(key === tab ? {} : {tab:key})} items={
    tab === 'competencies' ? [
      { key: 'competencies', label: 'Компетенции и шкалы', children: <Competencies {...props} /> },
      { key: 'groups', label: 'Группы компетенций', children: <Groups {...props} /> },
    ] : [
      { key: 'profiles', label: 'Профили должностей', children: <Profiles {...props} /> },
      { key: 'transitions', label: 'Карьерные маршруты', children: <Transitions {...props} /> },
    ]
  } />;
}
