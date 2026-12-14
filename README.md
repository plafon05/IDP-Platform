# IDP Platform

Корпоративная платформа развития сотрудников. Реализованы инфраструктурный этап и локальный сценарий Employee + Gateway + Notification + React SPA. Требования находятся в docs/ARCHITECTURE.md и docs/FUNCTIONALITY.md, проверки и ограничения — в docs/implementation-status.md.

## Запуск

Нужны Docker Compose, Python 3 и OpenSSL. Скрипт сохраняет существующие credentials, создаёт недостающие пароли сервисных ролей и постоянные RSA-ключи.

```sh
python3 deploy/bootstrap/configure.py
docker compose --env-file .env.bootstrap -f docker-compose.yml up --build -d
curl --fail http://localhost:8081/health/ready
```

Приложение — http://localhost:8081, почта Mailpit — http://localhost:8026. .env.bootstrap имеет права 0600 и исключён из Git. Ключи находятся в исключённом каталоге .secrets. Сохраните конфигурацию и ключи для повторного запуска существующих томов. Изменение env само по себе не меняет пароль уже созданной PostgreSQL-роли.

Для первого HR выполните одноразовую установку. Пароль пользователь устанавливает через письмо в Mailpit.

```sh
export BOOTSTRAP_HR_EMAIL="hr@example.test"
export BOOTSTRAP_HR_NAME="Администратор"
docker compose --env-file .env.bootstrap -f docker-compose.yml exec -T \
  -e BOOTSTRAP_HR_EMAIL -e BOOTSTRAP_HR_NAME employee /server bootstrap
```

Повторная установка при существующих аккаунтах отклоняется. После активации HR создаёт подразделения и сотрудников, назначает роли и область HR, меняет должность, подразделение, руководителя и активность. Сотрудник активирует аккаунт, входит, видит свой профиль, меняет пароль и подтверждает новый email. Руководитель получает доступ к актуальным непосредственным подчинённым. Сотрудники выдаются с серверной пагинацией 20/50/100 и поиском. Изменение кадровой записи использует revision и сохраняет предметную историю.

## Локальная безопасность и доставка

Employee хранит отдельные записи сотрудника и аккаунта, Argon2id-хеши, хеши одноразовых секретов и refresh-токенов. Gateway получает JWKS Employee, проверяет JWT и актуальную сессию, затем подписывает внутренний actor assertion отдельным ключом. Employee повторно проверяет доступ и область записи. Блокировка, смена пароля, подтверждение нового email и изменение ролей отзывают сессии. Повтор использованного refresh отзывает связанную сессию.

Access token находится в памяти SPA. Refresh cookie имеет HttpOnly и SameSite=Lax. Secure включается для HTTPS PUBLIC_ORIGIN. Локальный стенд использует HTTP на loopback. Все изменяющие пользовательские запросы требуют совпадающий Origin. Correlation ID создаётся Gateway и сохраняется в REST, событиях, доставке и JSON-журналах.

Письма идут через transactional outbox, закрытый локальный Kafka-сегмент Employee/Notification и устойчивые delivery_jobs. Повторы Kafka не создают второго задания доставки. SMTP использует Mailpit, сбои повторяются с ограниченным backoff. Payload служебной ссылки очищается после передачи в Kafka, истёкшие payload очищаются отдельно, тело задания — после доставки или истечения. Kafka auth-mail имеет retention 24 часа. При увеличении TTL ссылок необходимо согласовать retention. До подключения новых предметных consumers к Kafka нужны ACL для служебного топика.

Каждый сервис имеет отдельную БД и пароль приложения, отличающийся от административного. Kafka, PostgreSQL и MinIO не публикуют порты хоста. Приватные buckets подготовлены для следующих этапов. TLS/ACL и производственная топология проверяются отдельно от локального стенда.

Сроки настраиваются через ACCESS_TTL, REFRESH_TTL, SESSION_TTL, ACTIVATION_TTL и RESET_TTL. По умолчанию — 15 минут, 7 дней, 30 дней, 24 часа и 30 минут. Для ротации ключа Employee сохраните прежний открытый ключ в .secrets/employee-previous.pub, обновите пару employee.pem/employee.pub, задайте разные LOCAL_KEY_ID и PREVIOUS_KEY_ID и перезапустите Employee. JWKS публикует оба ключа. Прежний ключ сохраняют до истечения ранее выданных access-токенов.

## Проверки

```sh
for service in services/*; do
  (cd "$service" && go test -race ./... && go vet ./... && go build ./...) || exit 1
done
npm --prefix frontend ci
npm --prefix frontend run build
npm --prefix frontend test
npm --prefix frontend run lint
BOOTSTRAP_ENV_FILE=.env.bootstrap python3 tests/bootstrap.py
```

tests/bootstrap.py проверяет роли через аутентифицированный TCP, запрет административного доступа паролем приложения, повтор миграций, восстановление дампа в отдельную restore_check и отказ readiness при остановке Employee DB. Удаляется только созданная тестовая БД. tests/employee.py и tests/resilience.py предназначены для локального тестового стенда, создают тестовые записи, временно останавливают зависимости и возвращают их в работу.

Для автоматизированной тестовой установки с hr@example.test после bootstrap выполните tests/activate_installation.py. Он активирует тестовый HR через Mailpit и сохраняет случайный пароль в /tmp/idp-test-credentials.json с правами 0600. Затем:

```sh
python3 tests/employee.py
python3 tests/resilience.py
npm install --prefix /tmp/idp-browser-tests playwright@1.58.2
/tmp/idp-browser-tests/node_modules/.bin/playwright install chromium
NODE_PATH=/tmp/idp-browser-tests/node_modules node tests/browser.cjs
```

Браузерный тест использует отдельный профиль Chromium и проверяет создание сотрудника, письмо, активацию, вход и запрет чужих данных. В CI эти проверки выполняются на чистом стеке. OpenAPI — contracts/openapi, схемы событий — contracts/events. sqlc 1.29.0 генерируется по sqlc.yaml каждого предметного сервиса.

```sh
docker compose --env-file .env.bootstrap -f docker-compose.yml logs --tail=50
docker compose --env-file .env.bootstrap -f docker-compose.yml down
```

down сохраняет именованные тома. Основная конфигурация — docker-compose.yml. Имя проекта idp-bootstrap сохранено для использования существующих томов. Устаревшие конфигурации развёртывания монолита и связанные эксплуатационные скрипты удалены. Исходники backend и прежние страницы frontend остаются материалом для переноса следующих функций.

## Кадровые интеграции

```mermaid
flowchart LR
    SPA["SPA · вход и интерфейс HR"] -->|Code + PKCE| IAM["Внешний IAM"]
    SPA -->|API access token| GW["Gateway"]
    GW -->|JWKS| IAM
    GW -->|Контекст и actor assertion| EMP["Employee"]
    EMP -->|REST pull с cursor| HRIS["Внешняя HRIS"]
    EMP -->|Снимки, сопоставления, checkpoint и outbox| DB[("PostgreSQL Employee")]
    EMP -->|Кадровые события| EVENTS["employee.events.v1"]
    EMP -->|Служебные письма| AUTH["employee.auth-mail"]
    AUTH --> NOTIFY["Notification"]
```

### HRIS

В конфигурации Employee задайте `HRIS_URL` (HTTPS, полный адрес pull endpoint), постоянный `HRIS_SOURCE`, при необходимости `HRIS_TOKEN` и `HRIS_INTERVAL` (по умолчанию `5m`). Пустой URL отключает опрос. Используйте один источник и одинаковую конфигурацию на всех репликах Employee. Адаптер получит до 100 записей на страницу по opaque cursor с тайм-аутом 5 секунд. Контракт описывает снимки, порядок версий и неизменяемый ID записи. [OpenAPI HRIS](contracts/openapi/hris-pull.json)

Глобальный HR-администратор открывает **Интеграции**. Укажите соответствия внешних ID сотрудников и подразделений их UUID в IDP Platform. Для новых записей доступно явное создание после проверки. Точной паре кодов должности и квалификации соответствует UUID профиля Talent. Если отдельного кода квалификации нет, оставьте поле пустым. На этом этапе Employee хранит UUID профиля. Каталог и проверка существования профиля в Talent относятся к этапу 4.

Выберите приоритет для ФИО, оргструктуры и руководителя, должности и профиля, статуса трудоустройства. Начальный приоритет у IDP Platform. Аккаунт, подтверждённая почта, роли и ручная блокировка управляются локально. Новый подтверждённый HR сотрудник получает начальные кадровые данные из снимка, а в LOCAL также письмо активации. При связывании существующей записи первый внешний факт приёма закрепляется за её текущим `hire_id`. Повторный приём с новым `hire_key` требует приоритета HRIS для трудоустройства и известного подразделения и профиля. Прекращение трудоустройства приходит явным `employed: false`. Отсутствие записи в дельте сохраняет текущее состояние.

Проверьте сохранённый снимок, исправьте сопоставление или приоритет и выберите **Применить повторно**. Действие **Подтвердить приоритет** закрывает проверенное расхождение. После сбоя доступны код ошибки, ID и время попытки, последний успешный цикл. **Повторить синхронизацию** продолжает со сохранённого checkpoint. Ошибка конкретной страницы сохраняет её предыдущий checkpoint и ранее применённые страницы. [OpenAPI Employee](contracts/openapi/employee.json)

### OIDC и переход с LOCAL

1. Зарегистрируйте публичный SPA-клиент Authorization Code + PKCE S256 с redirect URI `<PUBLIC_ORIGIN>/oidc/callback`. Разрешите CORS для origin SPA при загрузке discovery и обмене кода. IAM выдаёт RS256 JWT access token для отдельной audience API с `typ=at+jwt` или `application/at+jwt`, `iss`, `aud`, `sub`, `exp`, `iat`, `jti` и `client_id` SPA. [RFC 9068](https://www.rfc-editor.org/rfc/rfc9068.html)
2. Задайте `OIDC_ISSUER`, `OIDC_CLIENT_ID`, `OIDC_AUDIENCE`, `OIDC_JWKS_URL` и при необходимости `OIDC_SCOPE` (по умолчанию `openid`). Пока `AUTH_MODE=LOCAL`, глобальный HR через **Интеграции** сохраняет проверенные `subject` для UUID сотрудников, включая свой аккаунт.
3. Пересоздайте Employee и Gateway с `AUTH_MODE=OIDC`. Входом, паролем и контактами для аутентификации управляет IAM. Доступ и роли определяет Employee. Выход завершает сеанс SPA. Сеанс корпоративного IAM управляется самим провайдером.
4. Для возврата пересоздайте оба контейнера с `AUTH_MODE=LOCAL`. Локальные учётные записи с подтверждённым паролем снова могут войти. Кадровая синхронизация управляется отдельно через `HRIS_URL`.

Провайдер конкретной организации требует проверки соответствия контрактам на своём стенде. В базовом Compose Kafka доступна только Employee и Notification через внутренний сегмент `auth-events`. Перед расширением доступа к брокеру применяются Kafka TLS и ACL согласно контракту событий. [Событийный транспорт](contracts/events/README.md)

### Проверки третьего этапа

- Контракт адаптера, проверка JWT и тесты ролей запускаются через `go test -race ./...` в модулях `services/employee` и `services/api-gateway`. Для PostgreSQL-сценария задайте `INTEGRATION_DATABASE_URL` с ролью `employee` в отдельной пустой тестовой БД после миграций 1–5 и запустите `go test -race -run TestPersonnelIntegrationsPostgres -count=1` в `services/employee`. Тест создаёт контрольные записи.
- Для браузерной проверки запустите Compose под именем `idp-stage3-verify` с портами 8081 и 8026, выполните bootstrap и `tests/activate_installation.py` для `hr@example.test`. На Docker Desktop выполните `NODE_PATH=/путь/к/node_modules bash tests/stage3-oidc.sh` с установленными Playwright и Chromium. Скрипт поднимает тестовые HRIS и IAM на порту 18443, проверяет разбор кадровых записей, привязку аккаунта и вход OIDC, затем возвращает проект в LOCAL. Для чистого альтернативного проекта задайте `STAGE3_PROJECT` с префиксом `idp-stage3-` и используйте то же имя при запуске Compose и bootstrap.
