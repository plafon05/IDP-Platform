# IDP Platform

<p align="center">
  <a href="https://github.com/plafon05/IDP-Platform/actions/workflows/ci.yml"><img src="https://github.com/plafon05/IDP-Platform/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
  <a href="go.work"><img src="https://img.shields.io/badge/Go-1.24-007D9C" alt="Go 1.24"></a>
  <a href="frontend/package.json"><img src="https://img.shields.io/badge/React-18-087EA4" alt="React 18"></a>
</p>

Корпоративная платформа развития сотрудников. Объединяет оценку компетенций, индивидуальные планы развития (ИПР), адаптацию, кадровый резерв и аналитику. Локальный режим работает автономно. Корпоративный вход по OIDC, кадровая система (HRIS) и система обучения (LMS) подключаются отдельно.

## Оглавление

- [Возможности](#возможности)
- [Архитектура](#архитектура)
- [Технологический стек](#технологический-стек)
- [Структура репозитория](#структура-репозитория)
- [Установка и запуск](#установка-и-запуск)
- [Тестирование и CI/CD](#тестирование-и-cicd)
- [Документация](#документация)

## Возможности

| Роль | Возможности |
| --- | --- |
| Сотрудник | Профиль развития и карьерные цели, самооценка и результаты оценки компетенций, выполнение заданий ИПР и адаптации, прохождение тестов, внешние курсы и уведомления. |
| Руководитель | Оценка компетенций подчинённых и анализ дефицитов, создание программ развития и тестов, назначение и завершение ИПР, проверка заданий и открытых ответов, рекомендации в кадровый резерв и аналитика команды. |
| HR | Ведение сотрудников и оргструктуры, управление ролями, каталогами компетенций и профилями должностей, шаблоны адаптации, решения по кадровому резерву, аналитика и отчёты в пределах назначенной области. Глобальный HR настраивает интеграции. |

## Архитектура

```mermaid
flowchart TB
    SPA["React SPA"] -->|REST и SSE| GW["API Gateway"]
    GW --> E["Employee"]
    GW --> T["Talent"]
    GW --> D["Development Plan"]
    GW --> N["Notification"]
    GW --> A["Analytics"]
    E --> K["Kafka"]
    T <--> K
    D <--> K
    K --> N
    K --> A
```

У каждого из пяти сервисов своя база PostgreSQL. Employee, Development Plan и Analytics используют MinIO для файлов и отчётов. Notification отправляет почту через SMTP, в локальном стенде её принимает Mailpit. Синхронные связи сервисов и внешние контуры приведены в [полной схеме](docs/ARCHITECTURE.md#21-карта-контейнеров).

## Технологический стек

| Категория | Технологии |
| --- | --- |
| Backend | Go 1.24, REST, SSE |
| Frontend | Node.js 24 для сборки, React 18, TypeScript 5.9, Vite 8, Ant Design 5, TanStack Query 5 |
| Данные | PostgreSQL 16, pgx/v5, sqlc, golang-migrate 4.18.3 |
| События и файлы | Apache Kafka 3.9.1, MinIO (S3) |
| Запуск и проверка | Docker Compose, NGINX 1.27, Mailpit 1.27, GitHub Actions, Vitest, Playwright |

## Структура репозитория

```text
.
├── .github/            # CI, релизные workflow и конфигурация тестового стенда
├── contracts/          # OpenAPI и JSON Schema событий
├── deploy/bootstrap/   # Конфигурация и инициализация локального стенда
├── docs/               # Требования, архитектура, диаграммы и статус
├── frontend/           # React SPA
├── platform/           # Общий пакет потребителей Kafka
├── services/           # API Gateway и пять Go-сервисов
├── tests/              # Интеграционные и браузерные сценарии
├── docker-compose.yml  # Локальный стенд
└── go.work             # Рабочее пространство Go
```

## Установка и запуск

### Системные требования и конфигурация

Нужны запущенный Docker с плагином Compose v2, Python 3, OpenSSL и curl. При первой сборке требуется доступ к реестрам образов, GitHub и источникам зависимостей. Запустите конфигуратор из корня репозитория.

```sh
python3 deploy/bootstrap/configure.py
```

Скрипт создаёт `.env.bootstrap` с правами `0600` и ключи в `.secrets/`, сохраняя существующие пароли и ключи. Параметры окружения перечислены в [шаблоне конфигурации](.env.example).

> [!IMPORTANT]
> Храните `.env.bootstrap` и `.secrets/` вместе с резервными копиями данных. Изменение пароля в env-файле само по себе не меняет пароль уже созданной роли PostgreSQL. Оставляйте локальный стенд с HTTP и Mailpit на loopback. Для корпоративной среды используйте [целевую конфигурацию с TLS](docs/ARCHITECTURE.md#122-целевая-корпоративная-конфигурация-из-общей-deployment).

### Запуск приложения

```sh
docker compose --env-file .env.bootstrap up --build -d
curl --fail http://localhost:8081/health/ready
```

Проверьте готовность после завершения запуска и миграций. Если сервисы ещё запускаются, повторите запрос.

### Первый HR-администратор

На новой установке в режиме LOCAL задайте адрес и имя первого HR. Bootstrap выполняется один раз и отклоняется при наличии аккаунтов.

```sh
docker compose --env-file .env.bootstrap exec -T \
  -e BOOTSTRAP_HR_EMAIL=hr@example.test \
  -e BOOTSTRAP_HR_NAME=Администратор employee /server bootstrap
```

Откройте письмо в Mailpit, перейдите по ссылке активации, задайте пароль и войдите в приложение.

### Адреса интерфейсов

| Интерфейс | Адрес |
| --- | --- |
| Приложение и API Gateway | [localhost:8081](http://localhost:8081) |
| Mailpit | [localhost:8026](http://localhost:8026) |
| Готовность Gateway | [localhost:8081/health/ready](http://localhost:8081/health/ready) |

### Остановка и обновление

```sh
docker compose --env-file .env.bootstrap down
```

Для обновления кода сделайте резервную копию данных и секретов, повторите подготовку конфигурации и запуск с прежним именем Compose-проекта. Compose применит миграции при запуске.

Повторный запуск `deploy/bootstrap/configure.py` добавляет отдельные credentials Employee для приватного bucket аватаров. В личном профиле можно загрузить JPEG или PNG размером до 5 МиБ и разрешением до 2048 × 2048.

> [!WARNING]
> Команда `down` сохраняет именованные тома. Флаг `--volumes` удаляет данные локального стенда, включая PostgreSQL, Kafka и MinIO.

## Тестирование и CI/CD

```sh
for module in platform/kafkaconsumer services/*; do
  (cd "$module" && go test -race ./... && go vet ./...) || exit 1
done
npm --prefix frontend ci
npm --prefix frontend run lint
npm --prefix frontend test
npm --prefix frontend run build
```

Сборка фронтенда включает проверку TypeScript. [CI](.github/workflows/ci.yml) запускается при push и pull request, проверяет сборку, контракты, миграции, интеграционные и браузерные сценарии на одноразовом Compose-стенде. Ручной запуск с параметром `operational` добавляет сценарии восстановления SMTP, SSE и Analytics. [Релизный workflow](.github/workflows/release.yml) повторно запускает CI перед публикацией образов в GHCR.

## Документация

| Документ | Назначение |
| --- | --- |
| [Функциональность](docs/FUNCTIONALITY.md) | Сценарии, роли и бизнес-правила |
| [Архитектура](docs/ARCHITECTURE.md) | Сервисы, взаимодействия, интеграции, развёртывание и эксплуатация |
| [Диаграммы](docs/diagrams/) | Исходники PlantUML |
| [FURPS+](docs/FURPS.md) и [функциональная матрица](docs/FURPS_FUNCTIONAL.md) | Требования, критерии и статусы |
| [OpenAPI](contracts/openapi/) и [схемы событий](contracts/events/) | Контракты REST API и Kafka |
| [План разработки](docs/development-plan.md) | Этапы, трассировка и критерии приёмки |
| [Статус реализации](docs/implementation-status.md) | Реализованные функции, выполненные проверки и открытые ограничения |
