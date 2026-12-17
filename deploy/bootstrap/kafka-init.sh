#!/bin/bash
set -euo pipefail
umask 077
config=$(mktemp)
trap 'rm -f "$config"' EXIT
cat >"$config" <<PROPERTIES
security.protocol=SASL_PLAINTEXT
sasl.mechanism=PLAIN
sasl.jaas.config=org.apache.kafka.common.security.plain.PlainLoginModule required username="admin" password="${KAFKA_ADMIN_PASSWORD}";
PROPERTIES
kafka() {
  local tool=$1
  shift
  "/opt/kafka/bin/kafka-$tool.sh" --bootstrap-server kafka:9092 --command-config "$config" "$@"
}
case "${1:-init}" in
  init) ;;
  *) kafka "$@"; exit ;;
esac
for ((attempt=0; attempt<30; attempt++)); do
  if kafka topics --list >/dev/null; then break; fi
  sleep 2
done
for topic in employee.auth-mail employee.events.v1 talent.events.v1 development.events.v1 notification.commands.v1; do
  kafka topics --create --if-not-exists --topic "$topic" --partitions 3 --replication-factor 1
done
kafka configs --alter --entity-type topics --entity-name employee.auth-mail --add-config retention.ms=86400000
kafka acls --add --allow-principal User:employee --operation Write --topic employee.auth-mail --topic employee.events.v1
kafka acls --add --allow-principal User:notification --operation Read --topic employee.auth-mail --group notification-auth-mail-v1
kafka acls --add --allow-principal User:talent --operation Read --topic employee.events.v1 --group talent-v1
kafka acls --add --allow-principal User:talent --operation Write --topic talent.events.v1

kafka acls --add --allow-principal User:development --operation Write --topic development.events.v1

kafka acls --add --allow-principal User:talent --operation Read --topic development.events.v1 --group talent-development-v1
kafka acls --add --allow-principal User:development --operation Read --topic talent.events.v1 --group development-talent-v1
kafka acls --add --allow-principal User:notification --operation Read --topic development.events.v1 --group notification-checkpoints-v1
kafka acls --add --allow-principal User:development --operation Read --topic employee.events.v1 --group development-adaptation-v1
kafka acls --add --allow-principal User:notification --operation Read --topic talent.events.v1 --group notification-talent-v1
for source in employee talent development; do
  kafka acls --add --allow-principal User:analytics --operation Read --topic "$source.events.v1" --group "analytics-$source-v1"
done
