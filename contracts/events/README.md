# Событийный транспорт

[Конверт v1](envelope.v1.schema.json) используется с ключом Kafka `aggregate_id`. Employee публикует `employee.hired.v1`, `employee.updated.v1` и `employee.deactivated.v1` в `employee.events.v1`. Поле `position_profile_id` в [кадровом payload](employee.personnel.v1.schema.json) опционально. При связывании существующего сотрудника с HRIS первый внешний факт приёма сохраняет его `hire_id`. Подтверждённый новый факт получает новый `hire_id` при сохранении `employee_id`. Создание и переименование подразделения публикуют `employee.organization_changed.v1` с версией подразделения. [Контракт оргструктуры](employee.organization.v1.schema.json)

Закрытый `employee.auth-mail` использует [служебный контракт](employee.auth-mail.v1.schema.json) и retention 24 часа. Локальный брокер требует SASL и отдельную учётную запись для каждого Kafka-клиента. Kafka-init настраивает ACL до запуска приложений.

| Учётная запись | Публикация | Чтение | Группа |
|---|---|---|---|
| Employee | `employee.auth-mail`, `employee.events.v1` | — | — |
| Notification | — | `employee.auth-mail` | `notification-auth-mail-v1` |
| Talent | `talent.events.v1` | `employee.events.v1` | `talent-v1` |

Обычные события на локальном стенде хранятся 30 дней. Talent публикует изменения справочника, версий требований, уровней руководителя и карьерной цели. События уровней содержат ссылку на запись оценки, её версию профиля и способ оценки. Текст основания доступен в истории внутри Talent. [Контракт событий Talent](talent.events.v1.schema.json)

Relay публикует после локального commit. Повторы доставки допустимы. Talent сохраняет `event_id` в одной транзакции с проекцией и подтверждает offset после commit. Версии сотрудника и подразделения защищают от позднего снимка. Для восполнения событий за пределами retention Talent постранично загружает снимки из Employee при запуске и периодически после него. Права доступа проверяются синхронно в Employee по текущей роли, сессии и области записи. Несовместимые изменения требуют новой версии схемы.
