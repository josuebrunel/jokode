package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"

	"github.com/josuebrunel/jokod/internal/domain"
)

type ndjsonEmitter struct {
	mu  sync.Mutex
	enc *json.Encoder
}

func newNDJSONEmitter(w io.Writer) *ndjsonEmitter {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return &ndjsonEmitter{enc: enc}
}

func (e *ndjsonEmitter) emit(eventType string, fields map[string]any) {
	if e == nil {
		return
	}
	event := map[string]any{"type": eventType}
	for k, v := range fields {
		event[k] = v
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	_ = e.enc.Encode(event)
}

func lastAssistantContent(history []domain.Message) string {
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role == "assistant" {
			return history[i].Content
		}
	}
	return ""
}

func exitCodeForError(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, context.Canceled):
		return 130
	case errors.Is(err, context.DeadlineExceeded):
		return 124
	default:
		return 1
	}
}
