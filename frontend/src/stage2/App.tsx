import { normalizeTimeZone, OrganizationTimeZone } from '../shared/ui/dateTime';
import { Analytics } from '../analytics/Analytics';
import { Reserve } from '../talent/Reserve';
import { useState, type ReactNode } from 'react';
import { QueryClient, QueryClientProvider, useQuery, useMutation } from '@tanstack/react-query';
import { Alert, Avatar, Button, Card, Checkbox, ConfigProvider, Form, Input, Modal, Result, Select, Space, Spin, Table, Typography } from 'antd';
import { BrowserRouter, Link, matchPath, Navigate, useLocation, useNavigate, useSearchParams } from 'react-router-dom';
import { Brand, PageHeading, StatusTag, WorkspaceShell } from './workspace';
import { availableSections, sections } from './navigation';
import { theme } from './theme';
import './workspace.css';
import ruRU from 'antd/es/locale/ru_RU';
import { oidcClient, type AuthConfig } from './oidc';
import { Integrations } from './Integrations';
import { Departments, Positions } from './Organization';
import { positionLabel, type Department, type Position } from './organizationTypes';
import { PersonTests, TestLibrary } from '../talent/Testing';
import { LearningAdmin, PersonLearning } from '../talent/Learning';
import { TalentCatalog } from '../talent/Catalog';
import { Development } from '../development/Development';
import { useNotificationInbox } from '../notifications/Inbox';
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
      UNAVAILABLE: 'Сервис временно недоступен', NOT_FOUND: 'Запись не найдена',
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
  return <AuthFrame title={purpose === 'activate' ? 'Активация аккаунта' : purpose === 'reset' ? 'Новый пароль' : 'Подтверждение адреса'}>
    {mutation.isSuccess ? <><Alert type="success" message="Данные сохранены. Войдите в аккаунт." /><Link to="/">Перейти ко входу</Link></> :
      <Form layout="vertical" onFinish={values => mutation.mutate(values as { password: string })}>
        {purpose !== 'confirm-email' && <Form.Item label="Пароль — от 12 до 128 символов" name="password" rules={[{ required: true, min: 12, max: 128, message: 'Введите пароль от 12 до 128 символов' }]}><Input.Password autoComplete="new-password" /></Form.Item>}
        <Failure error={mutation.error} /><Button htmlType="submit" type="primary" loading={mutation.isPending}>Подтвердить</Button>
      </Form>}
  </AuthFrame>;
}
function AuthFrame({ title, description, children }: { title: string; description?: string; children: ReactNode }) {
  return <main className="auth-screen"><div className="auth-layout">
    <div className="auth-intro"><Brand /><div>
      <h2>Развитие команды в одном месте</h2>
      <p>Планы развития, компетенции и результаты обучения сотрудников.</p>
    </div></div>
    <div className="auth-body"><h1>{title}</h1>{description && <p>{description}</p>}{children}</div>
  </div></main>;
}

function Login({ onLogin }: { onLogin: () => void }) {
  const { pathname } = useLocation();
  const navigate = useNavigate();
  const forgot = pathname === '/forgot-password';
  const mutation = useMutation({ mutationFn: async (values: { email: string; password: string }) => {
    if (forgot) { await api('/auth/forgot-password', { email: values.email }); return; }
    const result = await api<{ access_token: string }>('/auth/login', values); accessToken = result.access_token; onLogin();
  } });
  return <AuthFrame title={forgot ? 'Восстановление пароля' : 'Вход в аккаунт'}
    description={forgot ? 'Укажите адрес, связанный с вашей учётной записью.' : 'Войдите с рабочей почтой и паролем.'}>
    <Form key={pathname} layout="vertical" onFinish={values => mutation.mutate(values as { email: string; password: string })}>
      <Form.Item name="email" label="Электронная почта" rules={[...fieldRules, { type: 'email', message: 'Введите корректный адрес' }]}><Input autoComplete="username" /></Form.Item>
      {!forgot && <Form.Item name="password" label="Пароль" rules={fieldRules}><Input.Password autoComplete="current-password" /></Form.Item>}
      <Failure error={mutation.error} />
      {forgot && mutation.isSuccess && <Alert type="info" message="Если подтверждённый аккаунт существует, письмо отправлено." />}
      <div className="auth-actions"><Button type="primary" htmlType="submit" loading={mutation.isPending}>{forgot ? 'Отправить ссылку' : 'Войти'}</Button>
        <Button type="link" onClick={() => { mutation.reset(); navigate(forgot ? '/' : '/forgot-password'); }}>{forgot ? 'Вернуться ко входу' : 'Забыли пароль?'}</Button></div>
    </Form>
  </AuthFrame>;
}
function Profile({ user, onLogout, corporate }: { user: Identity; onLogout: () => void; corporate: boolean }) {
  const password = useMutation({ mutationFn: (values: unknown) => api('/me/password', values), onSuccess: onLogout });
  const email = useMutation({ mutationFn: (values: unknown) => api('/me/email', values) });
  return <div className="stack">
    <Card title="Учётная запись"><div className="person-cell"><Avatar size={48}>{user.full_name.split(/\s+/).slice(0, 2).map(part => part[0]).join('')}</Avatar>
      <div><strong>{user.full_name}</strong><small>{user.email}</small></div>
    </div></Card>
    {!corporate && <div className="form-grid"><Card title="Сменить пароль"><Form layout="vertical" onFinish={v => password.mutate(v)}>
      <Form.Item name="current_password" label="Текущий пароль" rules={fieldRules}><Input.Password autoComplete="current-password" /></Form.Item>
      <Form.Item name="password" label="Новый пароль" rules={[{ required: true, min: 12 }]}><Input.Password autoComplete="new-password" /></Form.Item>
      <Failure error={password.error} /><Button htmlType="submit" loading={password.isPending}>Сохранить и завершить сессии</Button>
    </Form></Card>
    <Card title="Изменить электронную почту"><Form layout="vertical" onFinish={v => email.mutate(v)}>
      <Form.Item name="email" label="Новый адрес" rules={[{ required: true, type: 'email' }]}><Input /></Form.Item>
      <Form.Item name="password" label="Текущий пароль" rules={fieldRules}><Input.Password autoComplete="current-password" /></Form.Item>
      <Failure error={email.error} />{email.isSuccess && <Alert type="success" message="На новый адрес отправлена ссылка подтверждения. До подтверждения действует прежний адрес." />}
      <Button htmlType="submit" loading={email.isPending}>Подтвердить новый адрес</Button>
    </Form></Card></div>}
  </div>;
}
function Directory({ user, corporate, personPath, mode }: {
  user: Identity; corporate: boolean; personPath: string; mode: 'employees' | 'team' | 'assessment';
}) {
  const [form] = Form.useForm<EmployeeInput>();
  const [editing, setEditing] = useState<string | null>(null);
  const [open, setOpen] = useState(false);
  const [loadError, setLoadError] = useState<unknown>(null);
  const [params, setParams] = useSearchParams();
  const requestedPage = Number(params.get('page'));
  const page = Number.isSafeInteger(requestedPage) && requestedPage > 0 ? requestedPage : 1;
  const requestedSize = Number(params.get('size'));
  const pageSize = [20,50,100].includes(requestedSize) ? requestedSize : 50;
  const search = params.get('q') || '';
  const [managerSearch, setManagerSearch] = useState('');
  const employees = useQuery({ queryKey: ['employees', mode, page, pageSize, search], queryFn: () => api<{ items: Employee[]; total: number }>('/employees?scope='+(mode==='employees'?'':'team')+'&limit='+pageSize+'&offset='+((page-1)*pageSize)+'&q='+encodeURIComponent(search)) });
  const managers = useQuery({ queryKey: ['managerOptions', managerSearch], queryFn: () => api<{items: Employee[]}>('/employees?limit=100&q='+encodeURIComponent(managerSearch)), enabled: open });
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
  return <Card title={mode==='assessment'?'Сотрудники для оценки':hr?'Кадровый справочник':'Сотрудники команды'}
      extra={hr && <Button type="primary" onClick={() => { setEditing(null); form.resetFields(); save.reset(); setOpen(true); }}>Создать сотрудника</Button>}>
    <div className="toolbar"><Input.Search className="directory-search" aria-label="Поиск сотрудника"
      placeholder="Имя или электронная почта" maxLength={100} key={search} defaultValue={search} allowClear
      onSearch={value => setParams({...(value.trim() ? {q:value.trim()} : {}), ...(pageSize !== 50 ? {size:String(pageSize)} : {})})} /></div>
    <Failure error={employees.error || departments.error || loadError} />
    <Modal open={open} title={editing ? 'Карточка сотрудника' : 'Новый сотрудник'} width={690} footer={null} onCancel={() => setOpen(false)} forceRender>
    <Form form={form} layout="vertical" initialValues={{ roles: ['employee'], active: true, position_id: '' }} onFinish={v => save.mutate(v)}>
      <div className="form-grid"><Form.Item name="full_name" label="ФИО — Обязательное поле" rules={fieldRules}><Input /></Form.Item>
      <Form.Item name="email" label="Электронная почта — Обязательное поле" rules={[{ required: true, type: 'email' }]}><Input disabled={!!editing} /></Form.Item></div>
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
    </Form></Modal>
    <Table<Employee> rowKey="id" loading={employees.isPending} dataSource={employees.data?.items} className="directory-table" pagination={{ current: page, pageSize, total: employees.data?.total, pageSizeOptions: [20, 50, 100], showSizeChanger: true, onChange: (nextPage, size) => setParams({ ...(search ? {q:search} : {}), page:String(nextPage), size:String(size) }) }} locale={{ emptyText: 'Сотрудников нет' }} columns={[
      { title: 'Сотрудник', render: (_, row) => <div className="person-cell">
        <Avatar>{row.full_name.split(/\s+/).slice(0, 2).map(part => part[0]).join('')}</Avatar>
        <div><strong>{row.full_name}</strong><small>{row.email}</small>
          <small className="directory-mobile-meta">{[row.position, row.active ? 'Активен' : 'Заблокирован'].filter(Boolean).join(' · ')}</small>
          {hr && user.hr_department_id === null && <Typography.Text copyable={{text:row.id,tooltips:['Скопировать ID сотрудника','ID скопирован']}} type="secondary">ID сотрудника</Typography.Text>}
        </div>
      </div> },
      { title: 'Должность', dataIndex: 'position', responsive: ['sm'] },
      { title: 'Статус', responsive: ['sm'], render: (_, row) => <StatusTag value={row.active ? 'completed' : 'blocked'}>{row.active ? 'Активен' : 'Заблокирован'}</StatusTag> },
      { title: 'Действия', render: (_, row) => <Space wrap>
        <Link to={personPath + '/' + row.id} state={{from:personPath + (params.size ? '?' + params : '')}}>{mode === 'assessment' ? 'Открыть оценку' : 'Профиль развития'}</Link>
        {hr && <Button onClick={() => void edit(row.id)}>Изменить</Button>}
      </Space> },
    ]} />
  </Card>;
}
const callbackURL = location.pathname === '/oidc/callback' ? location.href : null;
if (callbackURL) history.replaceState(null, '', '/');
let callbackRequest: Promise<void> | undefined;

function CorporateLogin({ config, error }: { config: Extract<AuthConfig, { mode: 'OIDC' }>; error: unknown }) {
  const { pathname, search } = useLocation();
  const login = useMutation({ mutationFn: () => oidcClient(config).signinRedirect({
    nonce: crypto.randomUUID(), state: { returnTo: pathname + search },
  }) });
  return <AuthFrame title="Корпоративный вход" description="Для входа используйте учётную запись организации.">
    {Boolean(login.error || error) && <Alert type="error" showIcon message="Корпоративный вход не выполнен. Проверьте доступ или повторите вход." />}
    <Button type="primary" block loading={login.isPending} onClick={() => login.mutate()}>Войти через корпоративный IAM</Button>
  </AuthFrame>;
}

function Workspace({ config }: { config: AuthConfig }) {
  const navigate = useNavigate();
  const session = useQuery({ queryKey: ['session'], queryFn: async () => {
    if (config.mode === 'OIDC') {
      if (callbackURL) {
        callbackRequest ??= oidcClient(config).signinRedirectCallback(callbackURL).then(user => {
          accessToken = user.access_token;
          const state = user.state as { returnTo?: unknown } | undefined;
          const target = state?.returnTo;
          if (typeof target === 'string' && target.startsWith('/') && !target.startsWith('//') && !target.includes('\\')) {
            void navigate(target, { replace: true });
          }
        });
        await callbackRequest;
      }
      return accessToken ? api<Identity>('/me') : null;
    }
    if (!accessToken) { const result = await api<{ access_token: string }>('/auth/refresh', {}); accessToken = result.access_token; }
    return api<Identity>('/me');
  } });
  const logout = async () => {
    if (config.mode === 'OIDC') await oidcClient(config).removeUser();
    else await api('/auth/logout', {}).catch(() => undefined);
    accessToken = null;
    client.clear();
    location.assign('/');
  };
  if (session.isPending) return <Spin fullscreen tip="Загрузка профиля" />;
  if (!session.data && config.mode === 'OIDC') return <CorporateLogin config={config} error={session.error} />;
  if (!session.data) return <Login onLogin={() => void client.invalidateQueries({ queryKey: ['session'] })} />;
  return <SignedIn user={session.data} corporate={config.mode === 'OIDC'} logout={() => void logout()} />;
}

function PersonRoute({ employee, name }: { employee: string; name?: string }) {
  const person = useQuery({
    queryKey: ['employee', employee],
    queryFn: () => api<{ profile: Employee }>('/employees/' + employee),
    enabled: !name,
  });
  return <PersonTalent request={api} employee={employee} name={name || person.data?.profile.full_name} />;
}

function SignedIn({ user, corporate, logout }: { user: Identity; corporate: boolean; logout: () => void }) {
  const { pathname, state } = useLocation();
  const hr = user.roles.includes('hr_admin');
  const manager = user.roles.includes('manager');
  const globalHR = hr && user.hr_department_id === null;
  const navigation = availableSections({ manager, hr, globalHR });
  const currentSection = sections.find(section => matchPath(section.path, pathname));
  const employeeRoute = ['/team', '/assessment', '/employees'].map(base => matchPath(base + '/:employeeId', pathname)).find(Boolean);
  const programRoute = matchPath('/programs/:programId', pathname);
  const taskRoute = matchPath('/plans/:planId/tasks/:taskId', pathname);
  const planRoute = taskRoute || matchPath('/plans/:planId', pathname);
  const from = (state as {from?:string} | null)?.from;
  const developmentSection = planRoute && (navigation.find(item => item.section.path === from?.split('?')[0]) ||
    navigation.find(item => item.section.id === 'development'));
  const current = navigation.find(item => item.section === currentSection ||
    employeeRoute?.pattern.path === item.section.path + '/:employeeId' ||
    item.section.id === 'programs' && programRoute ||
    item.section.id === 'notifications' && pathname === '/notifications/settings') || developmentSection || undefined;
  const notifications = useNotificationInbox({
    employee: user.employee_id, admin: globalHR, request: api, openStream: openNotificationStream,
    tab: pathname === '/notifications/settings' ? 'settings' : 'inbox', visible: current?.section.id === 'notifications',
  });

  if (pathname === '/' || pathname === '/forgot-password') return <Navigate to="/profile" replace />;
  let content: ReactNode;
  if (!current) {
    const forbidden = !!(currentSection || employeeRoute || programRoute);
    content = <Result status={forbidden ? '403' : '404'} title={forbidden ? 'Нет доступа к разделу' : 'Страница не найдена'}
      extra={<Link to="/profile">Вернуться в профиль</Link>} />;
  } else if (planRoute) {
    const { planId } = planRoute.params;
    const taskId = taskRoute?.params.taskId;
    content = <Development key={planId} request={api} user={user} initialPlan={planId} taskId={taskId} />;
  } else if (employeeRoute?.params.employeeId) {
    content = <><PageHeading area={current.area} title={current.section.id === 'assessment' ? 'Оценка компетенций' : 'Профиль развития сотрудника'}
      action={<Link className="action-link" to={from || current.section.path}>К списку сотрудников</Link>} />
      <PersonRoute key={employeeRoute.params.employeeId} employee={employeeRoute.params.employeeId} /></>;
  } else {
    const id = current.section.id;
    const screens: Record<SectionId, ReactNode> = {
      profile: <Profile user={user} corporate={corporate} onLogout={logout} />,
      talent: <PersonRoute employee={user.employee_id} name={user.full_name} />,
      reserve: <Reserve request={api} canConfigure={globalHR} />,
      development: <Development request={api} user={user} planScope="self" />,
      'team-plans': <Development request={api} user={user} planScope="team" />,
      programs: <Development request={api} user={user} initialTab="programs" programId={programRoute?.params.programId} />,
      adaptation: <Development request={api} user={user} initialTab="adaptation" />,
      'adaptation-admin': <Development request={api} user={user} initialTab="adaptation-templates" />,
      analytics: <Analytics request={api} />,
      'person-learning': <div className="stack">
        <PersonTests request={api} employee={user.employee_id} canSelf={user.roles.includes('employee')} canAssess={false} />
        <PersonLearning request={api} employee={user.employee_id} />
      </div>,
      tests: <TestLibrary request={api} actor={user.employee_id} manager={manager} admin={globalHR} />,
      learning: <LearningAdmin request={api} />,
      employees: <Directory mode="employees" user={user} corporate={corporate} personPath="/employees" />,
      team: <Directory mode="team" user={user} corporate={corporate} personPath="/team" />,
      assessment: <Directory mode="assessment" user={user} corporate={corporate} personPath="/assessment" />,
      departments: <Departments request={api} canManage={globalHR} />,
      positions: <Positions request={api} canManage={globalHR} />,
      integrations: <Integrations request={api} />,
      talentCatalog: <TalentCatalog request={api} />,
      'career-catalog': <TalentCatalog tab="profiles" request={api} />,
      notifications: notifications.panel,
    };
    content = <><PageHeading title={current.title} area={current.area} description={current.section.description} />{screens[id]}</>;
  }
  return <WorkspaceShell name={user.full_name} navigation={navigation} current={current} notifications={notifications.badge} logout={logout}>
    <div key={current?.section.id + (planRoute ? ':detail' : '')}>{content}</div>
  </WorkspaceShell>;
}

type SectionId = typeof sections[number]['id'];

function ConfiguredApp() {
  const config = useQuery({ queryKey: ['auth-config'], queryFn: async () => {
    const result = await api<AuthConfig>('/auth/config');
    authMode = result.mode;
    return result;
  } });
  const path = useLocation().pathname.slice(1);
  if (config.isPending) return <Spin fullscreen tip="Загрузка настроек входа" />;
  if (config.error || !config.data) return <Failure error={config.error} />;
  return (config.data.mode === 'LOCAL' && (path === 'activate' || path === 'reset' || path === 'confirm-email') ? <Challenge key={path} purpose={path} /> : <OrganizationTimeZone.Provider value={normalizeTimeZone(config.data.organization_time_zone)}><Workspace config={config.data} /></OrganizationTimeZone.Provider>);
}
export function App() {
  return <ConfigProvider locale={ruRU} theme={theme}><QueryClientProvider client={client}><BrowserRouter><ConfiguredApp /></BrowserRouter></QueryClientProvider></ConfigProvider>;
}
