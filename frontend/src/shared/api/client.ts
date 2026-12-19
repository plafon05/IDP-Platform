let accessToken: string | null = null;
let authMode: 'LOCAL' | 'OIDC' = 'LOCAL';
let refreshPromise: Promise<void> | null = null;
export function setAccessToken(token: string | null) {
  accessToken = token;
}

export function hasAccessToken() {
  return accessToken !== null;
}

export function setAuthMode(mode: typeof authMode) {
  authMode = mode;
}

export async function api<T>(path: string, body?: unknown, method = body === undefined ? 'GET' : 'POST', retry = true): Promise<T> {
  const response = await fetch('/api/v1' + path, {
    method, credentials: 'same-origin',
    headers: { ...(body instanceof FormData ? {} : { 'Content-Type': 'application/json' }), ...(accessToken ? { Authorization: 'Bearer ' + accessToken } : {}) },
    body: body === undefined ? undefined : body instanceof FormData ? body : JSON.stringify(body),
  });
  if (response.status === 401 && authMode === 'LOCAL' && !path.startsWith('/auth/') && retry) {
    refreshPromise ??= api<{ access_token: string }>('/auth/refresh', {}, 'POST', false).then(result => setAccessToken(result.access_token)).finally(() => { refreshPromise = null; });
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
      INVALID_INPUT: 'Проверьте введённые данные', INVALID_AVATAR: 'Загрузите изображение JPEG или PNG до 5 МБ и 2048 × 2048 пикселей',
      UNAVAILABLE: 'Сервис временно недоступен', NOT_FOUND: 'Запись не найдена',
      INVALID_PASSWORD: 'Пароль должен содержать от 12 до 128 байт', VERSION_CONFLICT: 'Запись уже изменена. Обновите страницу',
    };
    throw new Error((messages[error.code as string] || 'Не удалось выполнить операцию') + ' · ' + String(error.correlation_id || ''));
  }
  if (response.status === 204 || response.status === 202 && !path.startsWith('/analytics/')) return undefined as T;
  const type = response.headers.get('Content-Type') ?? '';
  return (type.startsWith('application/octet-stream') || type.startsWith('image/') || path.startsWith('/analytics/reports/') && path.endsWith('/file')
    ? await response.blob() : await response.json()) as T;
}
export async function openNotificationStream(after: number, signal: AbortSignal): Promise<Response> {
  const request=()=>fetch('/api/v1/notifications/stream',{
    credentials:'same-origin',signal,
    headers:{Accept:'text/event-stream','Last-Event-ID':String(after),...(accessToken?{Authorization:'Bearer '+accessToken}:{})},
  });
  const first=await request();
  if(first.status!==401 || authMode!=='LOCAL')return first;
  await first.body?.cancel();
  if(signal.aborted)throw new DOMException('Aborted','AbortError');
  await api('/me');
  return request();
}
