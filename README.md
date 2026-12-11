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

down сохраняет именованные тома. Основная конфигурация — docker-compose.yml. Имя проекта idp-bootstrap сохранено для использования существующих томов. Устаревшие конфигурации развёртывания монолита и связанные эксплуатационные скрипты удалены. Исходники backend и прежние страницы frontend остаются материалом для переноса следующих функций. Третий этап ещё не начат.
