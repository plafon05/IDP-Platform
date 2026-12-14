# Событийный транспорт

[Конверт v1](envelope.v1.schema.json) используется с ключом Kafka `aggregate_id`. Employee публикует `employee.hired.v1` и `employee.updated.v1` в `employee.events.v1`. Поле `position_profile_id` в [кадровом payload](employee.personnel.v1.schema.json) опционально и добавлено совместимо. При связывании существующего сотрудника с HRIS первый внешний факт приёма сохраняет его `hire_id`. Подтверждённый новый факт получает новый `hire_id` при сохранении `employee_id`.

Закрытый `employee.auth-mail` доступен только Employee и Notification в сети `auth-events`. Он использует [служебный контракт](employee.auth-mail.v1.schema.json) и отдельную короткую retention. Перед предоставлением доступа к брокеру другим сервисам нужны TLS и ACL. Employee получает право публикации, Notification — чтения топика со своей consumer group, другим потребителям закрыт служебный топик.

Relay публикует после локального commit. Повторы доставки допустимы. Consumer сохраняет `event_id` в одной транзакции с результатом и подтверждает offset после commit. Для предметной дедупликации потребитель также использует идентификатор бизнес-факта, например `hire_id`. Несовместимые изменения требуют новой версии схемы.

Прекращение трудоустройства через HRIS публикует `employee.deactivated.v1` с кадровым payload. Создание и переименование подразделения через HRIS публикуют `employee.organization_changed.v1` с версией подразделения. [Контракт оргструктуры](employee.organization.v1.schema.json)
