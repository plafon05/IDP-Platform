import { Analytics } from '../analytics/Analytics';
import { Reserve } from '../talent/Reserve';
import { useState } from 'react';
import { QueryClient, QueryClientProvider, useQuery, useMutation } from '@tanstack/react-query';
import { Alert, Button, Card, Checkbox, ConfigProvider, Form, Input, Layout, Select, Space, Spin, Table, Typography } from 'antd';
import ruRU from 'antd/locale/ru_RU';
import { oidcClient, type AuthConfig } from './oidc';
import { Integrations } from './Integrations';
import { Departments, Positions } from './Organization';
import { positionLabel, type Department, type Position } from './organizationTypes';
import { PersonTests, TestLibrary } from '../talent/Testing';
import { LearningAdmin, PersonLearning } from '../talent/Learning';
import { TalentCatalog } from '../talent/Catalog';
import { Development } from '../development/Development';
import { NotificationInbox } from '../notifications/Inbox';
import { PersonTalent } from '../talent/Profile';
import { catalogKey, catalogPath, type Catalog } from '../talent/api';

type Identity = { account_id: string; employee_id: string; full_name: string; email: string; roles: string[]; hr_department_id: string | null };
type Employee = { id: string; full_name: string; email: string; position: string; active: boolean; revision: number };
type EmployeeInput = {
  full_name: string; email: string; position?: string; position_id?: string | null; department_id?: string;
  manager_id?: string; position_profile_id?: string; roles: string[]; hr_department_id?: string; active: boolean; employed?: boolean; revision?: number;
};
const client = new QueryClient({ defaultOptions: { queries: { retry: false, refetchOnWindowFocus: false } } });
let accessToken: string | null = null;
let authMode: AuthConfig['mode'] = 'LOCAL';
let refreshPromise: Promise<void> | null = null;
async function api<T>(path: string, body?: unknown, method = body === undefined ? 'GET' : 'POST', retry = true): Promise<T> {
  const response = await fetch('/api/v1' + path, {
    method, credentials: 'same-origin',
    headers: { ...(body instanceof FormData ? {} : { 'Content-Type': 'application/json' }), ...(accessToken ? { Authorization: 'Bearer ' + accessToken } : {}) },
    body: body === undefined ? undefined : body instanceof FormData ? body : JSON.stringify(body),
  });
  if (response.status === 401 && authMode === 'LOCAL' && !path.startsWith('/auth/') && retry) {
    refreshPromise ??= api<{ access_token: string }>('/auth/refresh', {}, 'POST', false).then(result => { accessToken = result.access_token; }).finally(() => { refreshPromise = null; });
    await refreshPromise;
    return api<T>(path, body, method, false);
  }
  if (!response.ok) {
    const error = await response.json().catch(() => ({ code: 'UNAVAILABLE', correlation_id: response.headers.get('X-Request-ID') }));
    const messages: Record<string, string> = {
      UNAUTHORIZED: 'Вход не выполнен или сессия завершена', FORBIDDEN: 'Недостаточно прав',
      INVALID_CHALLENGE: 'Ссылка уже использована или срок её действия истёк',
      RATE_LIMITED: 'Слишком много попыток. Повторите через минуту', CONFLICT: 'Данные конфликтуют с существующей записью',
      HRIS_FIELD_OWNED: 'Этим кадровым полем управляет HRIS',
      DEPARTMENT_CYCLE: 'Выбранное подразделение образует цикл в оргструктуре',
      INVALID_POSITION: 'Выберите существующую кадровую должность',
      INVALID_POSITION_PROFILE: 'Выберите существующий профиль должности',
      PROJECTION_PENDING: 'Кадровые данные обновляются. Повторите через несколько секунд',
      INVALID_INPUT: 'Проверьте введённые данные',
      UNAVAILABLE: 'Сервис временно недоступен',
      INVALID_PASSWORD: 'Пароль должен содержать от 12 до 128 байт', VERSION_CONFLICT: 'Запись уже изменена. Обновите страницу',
    };
    throw new Error((messages[error.code as string] || 'Не удалось выполнить операцию') + ' · ' + String(error.correlation_id || ''));
  }
  if (response.status === 204 || response.status === 202 && !path.startsWith('/analytics/')) return undefined as T;
  const type = response.headers.get('Content-Type') ?? '';
  return (type.startsWith('application/octet-stream') || path.startsWith('/analytics/reports/') && path.endsWith('/file')
    ? await response.blob() : await response.json()) as T;
}
async function openNotificationStream(after: number, signal: AbortSignal): Promise<Response> {
  const request=()=>fetch('/api/v1/notifications/stream',{
    credentials:'same-origin',signal,
    headers:{Accept:'text/event-stream','Last-Event-ID':String(after),...(accessToken?{Authorization:'Bearer '+accessToken}:{})},
  });
  const first=await request();
  if(first.status!==401 || authMode!=='LOCAL')return first;
  await first.body?.cancel();
  if(signal.aborted)throw new DOMException('Aborted','AbortError');
  await api<Identity>('/me');
  return request();
}
function Failure({ error }: { error: unknown }) { return error ? <Alert type="error" showIcon message={error instanceof Error ? error.message : 'Ошибка загрузки'} /> : null; }
const fieldRules = [{ required: true, message: 'Обязательное поле' }];

const challengeToken = new URLSearchParams(location.hash.slice(1)).get('token') || '';
if (challengeToken) history.replaceState(null, '', location.pathname);
function Challenge({ purpose }: { purpose: 'activate' | 'reset' | 'confirm-email' }) {
  const token = challengeToken;
  const mutation = useMutation({ mutationFn: (values: { password?: string }) => api('/auth/' + purpose, { token, password: values.password || '' }) });
  return <Card title={purpose === 'activate' ? 'Активация аккаунта' : purpose === 'reset' ? 'Новый пароль' : 'Подтверждение адреса'}>
    {mutation.isSuccess ? <><Alert type="success" message="Данные сохранены. Войдите в аккаунт." /><a href="/">Перейти ко входу</a></> :
      <Form layout="vertical" onFinish={values => mutation.mutate(values as { password: string })}>
        {purpose !== 'confirm-email' && <Form.Item label="Пароль — от 12 до 128 символов" name="password" rules={[{ required: true, min: 12, max: 128, message: 'Введите пароль от 12 до 128 символов' }]}><Input.Password autoComplete="new-password" /></Form.Item>}
        <Failure error={mutation.error} /><Button htmlType="submit" type="primary" loading={mutation.isPending}>Подтвердить</Button>
      </Form>}
  </Card>;
}
function Login({ onLogin }: { onLogin: () => void }) {
  const [forgot, setForgot] = useState(false);
  const mutation = useMutation({ mutationFn: async (values: { email: string; password: string }) => {
    if (forgot) { await api('/auth/forgot-password', { email: values.email }); return; }
    const result = await api<{ access_token: string }>('/auth/login', values); accessToken = result.access_token; onLogin();
  } });
  return <Card title={forgot ? 'Восстановление пароля' : 'Вход в IDP Platform'} style={{ maxWidth: 460, margin: '80px auto' }}>
    <Form layout="vertical" onFinish={values => mutation.mutate(values as { email: string; password: string })}>
      <Form.Item name="email" label="Электронная почта" rules={[...fieldRules, { type: 'email', message: 'Введите корректный адрес' }]}><Input autoComplete="username" /></Form.Item>
      {!forgot && <Form.Item name="password" label="Пароль" rules={fieldRules}><Input.Password autoComplete="current-password" /></Form.Item>}
      <Failure error={mutation.error} />
      {forgot && mutation.isSuccess && <Alert type="info" message="Если подтверждённый аккаунт существует, письмо отправлено." />}
      <Space><Button type="primary" htmlType="submit" loading={mutation.isPending}>{forgot ? 'Отправить ссылку' : 'Войти'}</Button>
        <Button onClick={() => { setForgot(!forgot); mutation.reset(); }}>{forgot ? 'Вернуться ко входу' : 'Забыли пароль?'}</Button></Space>
    </Form>
  </Card>;
}
function Profile({ user, onLogout, corporate }: { user: Identity; onLogout: () => void; corporate: boolean }) {
  const password = useMutation({ mutationFn: (values: unknown) => api('/me/password', values), onSuccess: onLogout });
  const email = useMutation({ mutationFn: (values: unknown) => api('/me/email', values) });
  return <Space direction="vertical" style={{ width: '100%' }}>
    <Card title="Мой профиль"><Typography.Paragraph>{user.full_name}</Typography.Paragraph><Typography.Paragraph>{user.email}</Typography.Paragraph></Card>
    {!corporate && <><Card title="Сменить пароль"><Form layout="vertical" onFinish={v => password.mutate(v)}>
      <Form.Item name="current_password" label="Текущий пароль" rules={fieldRules}><Input.Password autoComplete="current-password" /></Form.Item>
      <Form.Item name="password" label="Новый пароль" rules={[{ required: true, min: 12 }]}><Input.Password autoComplete="new-password" /></Form.Item>
      <Failure error={password.error} /><Button htmlType="submit" loading={password.isPending}>Сохранить и завершить сессии</Button>
    </Form></Card>
    <Card title="Изменить электронную почту"><Form layout="vertical" onFinish={v => email.mutate(v)}>
      <Form.Item name="email" label="Новый адрес" rules={[{ required: true, type: 'email' }]}><Input /></Form.Item>
      <Form.Item name="password" label="Текущий пароль" rules={fieldRules}><Input.Password autoComplete="current-password" /></Form.Item>
      <Failure error={email.error} />{email.isSuccess && <Alert type="success" message="На новый адрес отправлена ссылка подтверждения. До подтверждения действует прежний адрес." />}
      <Button htmlType="submit" loading={email.isPending}>Подтвердить новый адрес</Button>
    </Form></Card></>}
  </Space>;
}
function Directory({ user, corporate, openTalent, mode }: {
  user: Identity; corporate: boolean; openTalent: (employee: Employee) => void; mode: 'employees' | 'team' | 'assessment';
}) {
  const [form] = Form.useForm<EmployeeInput>();
  const [editing, setEditing] = useState<string | null>(null);
  const [open, setOpen] = useState(false);
  const [loadError, setLoadError] = useState<unknown>(null);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(50);
  const [managerSearch, setManagerSearch] = useState('');
  const employees = useQuery({ queryKey: ['employees', mode, page, pageSize], queryFn: () => api<{ items: Employee[]; total: number }>('/employees?scope='+(mode==='employees'?'':'team')+'&limit='+pageSize+'&offset='+((page-1)*pageSize)) });
  const managers = useQuery({ queryKey: ['managerOptions', managerSearch], queryFn: () => api<{items: Employee[]}>('/employees?limit=100&q='+encodeURIComponent(managerSearch)) });
  const departments = useQuery({ queryKey: ['departments'], queryFn: () => api<Department[]>('/departments') });
  const save = useMutation({ mutationFn: (values: EmployeeInput) => api('/employees' + (editing ? '/' + editing : ''), values, editing ? 'PUT' : 'POST'),
    onSuccess: async () => { setOpen(false); form.resetFields(); await client.invalidateQueries({ queryKey: ['employees'] }); } });
  const hr = mode==='employees' && user.roles.includes('hr_admin');
  const positions = useQuery({ queryKey: ['positions'], queryFn: () => api<Position[]>('/positions'), enabled: hr && open });
  const catalog = useQuery({ queryKey: catalogKey, queryFn: () => api<Catalog>(catalogPath), enabled: hr && open });
  async function edit(id: string) {
    try {
      const result = await api<{ profile: EmployeeInput }>('/employees/' + id);
      setEditing(id); form.setFieldsValue(result.profile); save.reset(); setOpen(true); setLoadError(null);
    } catch (error) { setLoadError(error); }
  }
  return <Card title={mode==='assessment'?'Оценка сотрудников':hr?'Сотрудники':'Команда'}>
    <Failure error={employees.error || departments.error || loadError} />
    {hr && <Button type="primary" onClick={() => { setEditing(null); form.resetFields(); save.reset(); setOpen(!open); }}>Создать сотрудника</Button>}
    {open && <Form form={form} layout="vertical" initialValues={{ roles: ['employee'], active: true, position_id: '' }} onFinish={v => save.mutate(v)}>
      <Form.Item name="full_name" label="ФИО — Обязательное поле" rules={fieldRules}><Input /></Form.Item>
      <Form.Item name="email" label="Электронная почта — Обязательное поле" rules={[{ required: true, type: 'email' }]}><Input disabled={!!editing} /></Form.Item>
      <Form.Item name="position_id" label="Должность" getValueFromEvent={(value?: string) => value ?? ''}>
        <Select allowClear showSearch optionFilterProp="label" loading={positions.isFetching} disabled={positions.isError}
          onChange={() => form.setFieldValue('position_profile_id', '')}
          options={positions.data?.map(position => ({ value: position.id, label: positionLabel(position) }))} />
      </Form.Item>
      <Form.Item name="position_profile_id" label="Профиль должности" getValueFromEvent={(value?: string) => value ?? ''}>
        <Select allowClear showSearch optionFilterProp="label" loading={catalog.isFetching} disabled={catalog.isError}
          options={catalog.data?.profiles.map(profile => ({ value: profile.id, label: profile.name }))} />
      </Form.Item>
      <Failure error={catalog.error || positions.error} />
      <Form.Item name="department_id" label="Подразделение"><Select allowClear options={departments.data?.map(d => ({ value: d.id, label: d.name }))} /></Form.Item>
      <Form.Item name="manager_id" label="Руководитель"><Select allowClear showSearch filterOption={false} onSearch={setManagerSearch} options={managers.data?.items.filter(e => e.id !== editing).map(e => ({ value: e.id, label: e.full_name }))} /></Form.Item>
      <Form.Item name="roles" label="Роли — Обязательное поле" rules={fieldRules}><Select mode="multiple" options={[{ value: 'employee', label: 'Сотрудник' }, { value: 'manager', label: 'Руководитель' }, { value: 'hr_admin', label: 'HR-администратор' }]} /></Form.Item>
      <Form.Item name="hr_department_id" label="Область HR (одно подразделение или вся организация)"><Select allowClear options={departments.data?.map(d => ({ value: d.id, label: d.name }))} /></Form.Item>
      <Form.Item name="active" valuePropName="checked"><Checkbox>Разрешён доступ сотрудника</Checkbox></Form.Item>
      {editing && <Form.Item name="employed" valuePropName="checked"><Checkbox>Трудоустроен</Checkbox></Form.Item>}
      <Form.Item name="revision" hidden><Input /></Form.Item>
      <Failure error={save.error} />
      <Space><Button type="primary" htmlType="submit" loading={save.isPending}>{editing ? 'Сохранить изменения' : corporate ? 'Создать сотрудника' : 'Создать и отправить активацию'}</Button><Button onClick={() => setOpen(false)}>Отмена</Button></Space>
    </Form>}
    <Table<Employee> rowKey="id" loading={employees.isPending} dataSource={employees.data?.items} pagination={{ current: page, pageSize, total: employees.data?.total, pageSizeOptions: [20, 50, 100], showSizeChanger: true, onChange: (nextPage, size) => { setPage(nextPage); setPageSize(size); } }} locale={{ emptyText: 'Сотрудников нет' }} columns={[
      { title: 'ФИО', dataIndex: 'full_name', render: (name: string, row: Employee) => hr && user.hr_department_id === null ? <Space direction="vertical" size={0}>{name}<Typography.Text copyable type="secondary">{row.id}</Typography.Text></Space> : name }, { title: 'Почта', dataIndex: 'email' }, { title: 'Должность', dataIndex: 'position' },
      { title: 'Статус', render: (_, row) => row.active ? 'Активен' : 'Заблокирован' },
      { title: 'Действия', render: (_, row) => <Space wrap>
        <Button onClick={() => openTalent(row)}>Профиль развития</Button>
        {hr && <Button onClick={() => void edit(row.id)}>Изменить</Button>}
      </Space> },
    ]} />
  </Card>;
}
const callbackURL = location.pathname === '/oidc/callback' ? location.href : null;
if (callbackURL) history.replaceState(null, '', '/');
let callbackRequest: Promise<void> | undefined;

function CorporateLogin({ config, error }: { config: Extract<AuthConfig, { mode: 'OIDC' }>; error: unknown }) {
  const login = useMutation({ mutationFn: () => oidcClient(config).signinRedirect({ nonce: crypto.randomUUID() }) });
  return <Card title="Вход в IDP Platform" style={{ maxWidth: 460, margin: '80px auto' }}>
    {Boolean(login.error || error) && <Alert type="error" showIcon message="Корпоративный вход не выполнен. Проверьте доступ или повторите вход." />}
    <Button type="primary" loading={login.isPending} onClick={() => login.mutate()}>Войти через корпоративный IAM</Button>
  </Card>;
}

function Workspace({ config }: { config: AuthConfig }) {
  const [page, setPage] = useState('profile');
  const [noticePlan,setNoticePlan]=useState<string>();
  const [talentEmployee, setTalentEmployee] = useState<{ id: string; name: string }>();
  const session = useQuery({ queryKey: ['session'], queryFn: async () => {
    if (config.mode === 'OIDC') {
      if (callbackURL) {
        callbackRequest ??= oidcClient(config).signinRedirectCallback(callbackURL).then(user => { accessToken = user.access_token; });
        await callbackRequest;
      }
      return accessToken ? api<Identity>('/me') : null;
    }
    if (!accessToken) { const result = await api<{ access_token: string }>('/auth/refresh', {}); accessToken = result.access_token; }
    return api<Identity>('/me');
  } });
  const logout = async () => {
    if (config.mode === 'OIDC') await oidcClient(config).removeUser();
    else await api('/auth/logout', {}).catch(() => undefined); accessToken = null; client.clear(); location.assign('/'); };
  if (session.isPending) return <Spin fullscreen tip="Загрузка профиля" />;
  if (!session.data && config.mode === 'OIDC') return <CorporateLogin config={config} error={session.error} />;
  if (!session.data) return <Login onLogin={() => void client.invalidateQueries({ queryKey: ['session'] })} />;
  const user = session.data;
  const hr = user.roles.includes('hr_admin');
  const manager = user.roles.includes('manager');
  const integrations = hr && user.hr_department_id === null;
  function openPlan(id: string) {setNoticePlan(id);setPage('notice-plan');}
  return <Layout style={{ minHeight: '100vh' }}><Layout.Header style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', background: '#fff' }}>
    <Typography.Title level={4} style={{ margin: 0 }}>IDP Platform</Typography.Title><Space><span>{user.full_name}</span><NotificationInbox employee={user.employee_id} admin={integrations} request={api} openStream={openNotificationStream} openPlan={id=>{setNoticePlan(id);setPage("notice-plan");}}/><Button onClick={() => void logout()}>Выйти</Button></Space>
  </Layout.Header><Layout.Content style={{ maxWidth: 1100, width: '100%', margin: '24px auto', padding: 16 }}>
    <Space wrap style={{ marginBottom: 20 }}><Button onClick={() => setPage('profile')}>Мой профиль</Button>
      <Button onClick={() => setPage("development")}>Мой ИПР</Button>
      {manager && <><Button onClick={()=>setPage('team-plans')}>ИПР команды</Button>
        <Button onClick={()=>setPage('programs')}>Планы развития</Button>
        <Button onClick={()=>setPage('assessment')}>Оценка</Button></>}
      <Button onClick={()=>setPage("adaptation")}>Адаптация</Button>
      {(integrations || user.roles.includes("manager")) && <Button onClick={() => setPage("tests")}>Библиотека тестов</Button>}
      <Button onClick={()=>setPage('person-learning')}>Обучение</Button>
      {integrations && <Button onClick={() => setPage("learning")}>Настройки LMS</Button>}
      <Button onClick={() => { setTalentEmployee({ id: user.employee_id, name: user.full_name }); setPage('talent'); }}>{hr?'Мои компетенции':'Компетенции'}</Button>
      {hr && <><Button onClick={() => setPage('talentCatalog')}>Компетенции</Button>
        <Button onClick={()=>setPage('career-catalog')}>Карьерные профили</Button></>}
      {hr && <Button onClick={()=>setPage('employees')}>Сотрудники</Button>}
      {manager && <Button onClick={()=>setPage('team')}>Команда</Button>}
      {(hr || manager) && <Button onClick={()=>setPage('analytics')}>Аналитика</Button>}
      {user.roles.includes('hr_admin') && <><Button onClick={() => setPage('departments')}>Оргструктура</Button><Button onClick={() => setPage('positions')}>Кадровые должности</Button></>}
      {(user.roles.includes('manager') || user.roles.includes('hr_admin')) &&
        <Button onClick={() => setPage('reserve')}>Кадровый резерв</Button>}
      {integrations && <Button onClick={() => setPage('integrations')}>Интеграции</Button>}</Space>
    {page === 'reserve' && (user.roles.includes('manager') || user.roles.includes('hr_admin')) && <Reserve request={api} canConfigure={integrations}/> }
    {page === 'development' && <Development key="idp" request={api} user={user} planScope="self"/>}
    {page === 'employee-plans' && hr && <Development key="employee-plans" request={api} user={user}/> }
    {page === 'team-plans' && manager && <Development key="team-plans" request={api} user={user} planScope="team"/>}
    {page === 'programs' && manager && <Development key="programs" request={api} user={user} initialTab="programs"/>}
    {page === 'analytics' && (hr || manager) && <Analytics request={api} openPlan={openPlan}/>}
    {page === 'person-learning' && <Space direction="vertical" style={{width:'100%'}}>
      <PersonTests request={api} employee={user.employee_id} canSelf={user.roles.includes('employee')} canAssess={false}/>
      <PersonLearning request={api} employee={user.employee_id}/>
    </Space>}
    {page === 'notice-plan' && noticePlan && <Development key={noticePlan} request={api} user={user} initialPlan={noticePlan}/>}
    {page === 'adaptation' && <Development key="adaptation" request={api} user={user} initialTab={integrations?'adaptation-templates':'adaptation'}/>}
    {page === 'tests' && (integrations || user.roles.includes('manager')) && <TestLibrary request={api} actor={user.employee_id} manager={user.roles.includes('manager')} admin={integrations} />}
    {page === 'learning' && integrations && <LearningAdmin request={api} />}
    {page === 'profile' && <Profile user={user} corporate={config.mode === 'OIDC'} onLogout={() => void logout()} />}
    {(page==='employees'||page==='team'||page==='assessment') && <Directory key={page} mode={page} user={user} corporate={config.mode === 'OIDC'} openTalent={employee => {
      setTalentEmployee({ id: employee.id, name: employee.full_name }); setPage('talent');
    }} />}{page === 'departments' && <Departments request={api} canManage={integrations} />}{page === 'positions' && <Positions request={api} canManage={integrations} />}
    {page === 'integrations' && integrations && <Integrations request={api} />}
    {page === 'talentCatalog' && hr && <TalentCatalog key="competencies" request={api}/>}
    {page === 'career-catalog' && hr && <TalentCatalog key="profiles" tab="profiles" request={api}/>}
    {page === 'talent' && talentEmployee && <PersonTalent key={talentEmployee.id} request={api} employee={talentEmployee.id} name={talentEmployee.name} openPlan={id=>{setNoticePlan(id);setPage("notice-plan");}} />}
  </Layout.Content></Layout>;
}
function ConfiguredApp() {
  const config = useQuery({ queryKey: ['auth-config'], queryFn: async () => {
    const result = await api<AuthConfig>('/auth/config');
    authMode = result.mode;
    return result;
  } });
  if (config.isPending) return <Spin fullscreen tip="Загрузка настроек входа" />;
  if (config.error || !config.data) return <Failure error={config.error} />;
  const path = location.pathname.slice(1);
  return (config.data.mode === 'LOCAL' && (path === 'activate' || path === 'reset' || path === 'confirm-email') ? <main style={{ maxWidth: 520, margin: '80px auto', padding: 16 }}><Challenge purpose={path} /></main> : <Workspace config={config.data} />);
}
export function App() {
  return <ConfigProvider locale={ruRU}><QueryClientProvider client={client}><ConfiguredApp /></QueryClientProvider></ConfigProvider>;
}
