# IDP Platform

Корпоративная платформа развития сотрудников. Архитектура — docs/ARCHITECTURE.md, функциональность — docs/FUNCTIONALITY.md, план — docs/development-plan.md, результаты — docs/implementation-status.md.

Реализован инфраструктурный фундамент. Пять независимых Go-сервисов и Go Gateway предоставляют диагностический API. У каждого предметного сервиса собственный PostgreSQL instance, БД и ограниченная роль. Миграции выполняются отдельными заданиями до старта сервиса. Kafka, MinIO и Mailpit работают внутри локального Compose. Прикладная аутентификация начинается на втором этапе.

## Локальный запуск

Нужны Docker Desktop / Docker Compose, Go 1.24 и Python 3 для проверок. Скопируйте .env.bootstrap.example в .env.bootstrap и замените placeholders случайными URL-safe значениями, например результатом openssl rand -hex 24. Сохраните этот файл для повторного запуска с теми же томами.

```sh
docker compose --env-file .env.bootstrap -f compose.bootstrap.yml up --build -d
curl --fail http://localhost:8081/health/live
curl --fail http://localhost:8081/health/ready
docker compose --env-file .env.bootstrap -f compose.bootstrap.yml ps -a
```

Gateway доступен на localhost:8081, Mailpit — localhost:8026. Сервисы и хранилища не публикуют порты хоста. Readiness Gateway проверяет все пять сервисов, каждый из которых выполняет аутентифицированный SQL-запрос версии миграции и dirty-флага. Kafka и SMTP не блокируют готовность операций с локальной БД.

При первом старте PostgreSQL создаёт ограниченные роли. golang-migrate v4.18.3 применяет базовые схемы outbox и processed_events. kafka-init идемпотентно создаёт четыре топика, storage-init — приватные buckets avatars, attachments и reports. Их успешное завершение видно в ps -a как Exited (0). При повторном запуске сохраняются данные в именованных томах проекта idp-bootstrap.

```sh
docker compose --env-file .env.bootstrap -f compose.bootstrap.yml logs --tail=50
docker compose --env-file .env.bootstrap -f compose.bootstrap.yml down
```

down сохраняет тома. Конфигурация предназначена для изолированной локальной среды, соединения внутри неё без TLS. Целевые TLS, ACL и реплики описаны в архитектуре и проверяются на отдельном стенде.

## Проверки

```sh
for service in services/*; do
  (cd "$service" && go test -race ./... && go vet ./... && go build ./...) || exit 1
done
BOOTSTRAP_ENV_FILE=.env.bootstrap python3 tests/bootstrap.py
```

Интеграционный тест использует исключительно bootstrap-стек. Он проверяет роли и отказ межсервисного доступа к БД, повтор миграций, восстанавливает dump в отдельную restore_check и удаляет только эту тестовую БД. Затем временно останавливает employee-db, ожидает 503 readiness и 200 liveness и запускает БД снова.

sqlc 1.29.0 генерирует код запросов отдельно в каждом сервисе:

```sh
for service in employee talent development-plan notification analytics; do
  docker run --rm -v "$PWD:/src" -w "/src/services/$service" sqlc/sqlc:1.29.0 generate || exit 1
done
```

OpenAPI диагностического API и формат ошибок — contracts/openapi/foundation.json. Конверт событий и правила повторов — contracts/events. CI foundation.yml повторяет сборку, генерацию и интеграционные проверки. Прикладные payload добавляются вместе с соответствующими сценариями.

Исходные backend/frontend сохранены для переноса пригодных функций. Bootstrap их не запускает. Прежние docker-compose.yml, docker-compose.prod.yml и DEPLOYMENT.md описывают прототип. Пользовательские данные прототипа не переносятся и не удаляются автоматически.
