package assistant

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStreamSequenceAndAfter(t *testing.T) {
	stream := NewStream(1 << 20)
	for i := 0; i < 3; i++ {
		if seq := stream.Publish(Event{Type: "text_delta", Text: fmt.Sprint(i)}); seq != int64(i+1) {
			t.Fatalf("seq = %d", seq)
		}
	}
	after := stream.After(1)
	if len(after) != 2 || after[0].Text != "1" {
		t.Fatalf("after = %+v", after)
	}
	if len(stream.After(3)) != 0 {
		t.Fatal("after the last event must be empty")
	}
}

func TestStreamBufferIsBounded(t *testing.T) {
	stream := NewStream(64)
	for i := 0; i < 100; i++ {
		stream.Publish(Event{Type: "text_delta", Text: strings.Repeat("x", 20)})
	}
	if len(stream.After(0)) > 4 {
		t.Fatalf("buffer kept %d events, want <= 4", len(stream.After(0)))
	}
}

func TestStreamWriteSSE(t *testing.T) {
	stream := NewStream(1 << 20)
	stream.Publish(Event{Type: "text_delta", Text: "hi"})
	recorder := httptest.NewRecorder()
	if err := stream.WriteSSE(recorder, stream.After(0)); err != nil {
		t.Fatalf("WriteSSE: %v", err)
	}
	body := recorder.Body.String()
	if !strings.Contains(body, "id: 1\n") || !strings.Contains(body, "data: {") ||
		!strings.Contains(body, `"type":"text_delta"`) {
		t.Fatalf("sse = %q", body)
	}
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
}

func TestEncodeEventCarriesSequence(t *testing.T) {
	payload, err := EncodeEvent(Event{Type: "run_finished", Seq: 7})
	if err != nil {
		t.Fatalf("EncodeEvent: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if decoded["seq"] != float64(7) || decoded["type"] != "run_finished" {
		t.Fatalf("decoded = %v", decoded)
	}
}
