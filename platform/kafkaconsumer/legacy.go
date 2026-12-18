package kafkaconsumer

import (
	"encoding/hex"
	"strings"
)

// NormalizeEmployeeCorrelation accepts the compact request IDs written to the
// employee stream before Gateway started formatting them as UUIDs.
func NormalizeEmployeeCorrelation(topic, id string) string {
	if topic != "employee.events.v1" || len(id) != 32 || strings.ToLower(id) != id {
		return id
	}
	if _, err := hex.DecodeString(id); err != nil {
		return id
	}
	return strings.Join([]string{id[:8], id[8:12], id[12:16], id[16:20], id[20:]}, "-")
}
