package main

import (
	"context"
	"errors"
	"io"

	"github.com/ly-solutions/harnessly/internal/voice"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// v2Voice is wire.Server.Voice on the machine's dictation: the decoder and the recognition service of the Legacy
// page's microphone, for a whole recording, with the engine the person picked for dictation.
func v2Voice(s *voice.Server) func(context.Context, io.Reader, string, string) (wire.Transcript, error) {
	return func(ctx context.Context, audio io.Reader, lang, engine string) (wire.Transcript, error) {
		text, here, err := s.Transcribe(ctx, audio, lang, engine)
		var verr *voice.Error
		if errors.As(err, &verr) && verr.Unavailable {
			return wire.Transcript{}, wire.ErrVoiceUnavailable
		}
		if verr != nil {
			// The service's or the decoder's own words (no key for the picked model, an unreadable recording): the person
			// sees them instead of "an error on the machine".
			return wire.Transcript{}, &wire.VoiceFailure{Message: verr.Message, Reason: wire.VoiceReason(verr.Why)}
		}
		return wire.Transcript{Text: text, Here: wire.VoiceReason(here)}, err
	}
}
