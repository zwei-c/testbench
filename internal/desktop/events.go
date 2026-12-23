package desktop

// EventEnvelope mirrors the legacy event-bus envelope, so the
// frontend stores can keep consuming the same topic/type/data shape while the
// transport becomes Wails v3 events.
type EventEnvelope struct {
	Topic string `json:"topic"`
	Type  string `json:"type"`
	Data  any    `json:"data"`
}
