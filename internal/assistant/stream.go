package assistant

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
)

// Stream buffers run events for SSE delivery and reconnect replay. The buffer is
// bounded: when it overflows, the oldest events are dropped.
type Stream struct {
	mu      sync.Mutex
	max     int
	events  []Event
	size    int
	lastSeq int64
}

// NewStream returns a stream that keeps at most maxBufferedBytes of encoded events.
func NewStream(maxBufferedBytes int) *Stream {
	return &Stream{max: maxBufferedBytes}
}

// Publish assigns the next sequence number and buffers the event.
func (s *Stream) Publish(event Event) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastSeq++
	event.Seq = s.lastSeq
	encoded, _ := json.Marshal(event)
	s.events = append(s.events, event)
	s.size += len(encoded)
	for s.size > s.max && len(s.events) > 1 {
		dropped, _ := json.Marshal(s.events[0])
		s.size -= len(dropped)
		s.events = s.events[1:]
	}
	return event.Seq
}

// After returns the buffered events with a sequence number greater than seq.
func (s *Stream) After(seq int64) []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]Event, 0, len(s.events))
	for _, event := range s.events {
		if event.Seq > seq {
			result = append(result, event)
		}
	}
	return result
}

// LastSeq returns the most recently assigned sequence number.
func (s *Stream) LastSeq() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastSeq
}

// EncodeEvent returns the JSON payload of one event.
func EncodeEvent(event Event) ([]byte, error) {
	return json.Marshal(event)
}

// WriteSSE writes events as server-sent events and flushes each one.
func (s *Stream) WriteSSE(w http.ResponseWriter, events []Event) error {
	flusher, _ := w.(http.Flusher)
	for _, event := range events {
		payload, err := EncodeEvent(event)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", event.Seq, payload); err != nil {
			return err
		}
		if flusher != nil {
			flusher.Flush()
		}
	}
	return nil
}
