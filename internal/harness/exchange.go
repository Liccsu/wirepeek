package harness

import (
	"context"
	"fmt"

	"github.com/Liccsu/wirepeek/internal/engine"
)

type SendInput struct {
	Data   string `json:"data" jsonschema:"UTF-8 text or hexadecimal byte pairs. At most 65536 input bytes."`
	Mode   string `json:"mode" jsonschema:"ascii (UTF-8), gbk, gb18030 or hex"`
	Ending string `json:"ending" jsonschema:"raw, lf or crlf"`
}
type Pattern struct {
	Text  string `json:"text" jsonschema:"Literal, Go regex or hex bytes. Maximum 512 UTF-8 bytes."`
	Regex bool   `json:"regex,omitempty"`
	Case  bool   `json:"case,omitempty" jsonschema:"Match case in text mode"`
	Hex   bool   `json:"hex,omitempty" jsonschema:"Match raw bytes, including CR and LF. Incompatible with regex."`
}

func (p Pattern) query() engine.Query {
	return engine.Query{Text: p.Text, Regex: p.Regex, Case: p.Case, Hex: p.Hex}
}

type WaitInput struct {
	Pattern
	CompleteOnly bool `json:"completeOnly,omitempty" jsonschema:"Skip the live unterminated line"`
	TimeoutMS    int  `json:"timeoutMs,omitempty" jsonschema:"Default 5000, maximum 120000"`
}

type waitLogInput struct {
	WaitInput
	Cursor *engine.Cursor `json:"cursor,omitempty" jsonschema:"Opaque position from send, mark_log or a previous match. Omit to include retained history."`
}

type exchangeInput struct {
	SendInput
	Expect WaitInput `json:"expect"`
}

func (s *service) exchange() {
	tool(s, "mark_log", "Mark the current RX position, including bytes in the pending line. Reuse the cursor after a trigger or action.", read, func(_ context.Context, _ empty) (any, error) {
		cursor, err := s.Engine.Mark()
		return fields{"cursor": cursor}, err
	})
	tool(s, "wait_for_log", "Wait for data after an optional cursor. Text matches one line. Hex can span line boundaries. Timeout, expired cursor and input loss are tool errors.", read, func(ctx context.Context, in waitLogInput) (any, error) {
		ctx, cancel, err := withTimeout(ctx, in.TimeoutMS, 5000)
		if err != nil {
			return nil, err
		}
		defer cancel()
		match, err := s.Engine.WaitForLog(ctx, in.query(), in.Cursor, in.CompleteOnly)
		return match, s.failure(err)
	})
	tool(s, "send", "Write exactly once to the connected device. Returns bytes written and the RX cursor from BEFORE the write. Use that cursor in wait_for_log.", device, func(ctx context.Context, in SendInput) (any, error) {
		sent, err := s.Engine.SendMarked(ctx, in.Data, in.Mode, in.Ending)
		if err != nil {
			return nil, fmt.Errorf("sent %d bytes: %w", sent.Bytes, err)
		}
		return sent, nil
	})
	tool(s, "send_and_wait", "Validate an expectation, write once, and assert a fresh response. A timeout does not undo the write. Never resend blindly.", device, func(ctx context.Context, in exchangeInput) (any, error) {
		ctx, cancel, err := withTimeout(ctx, in.Expect.TimeoutMS, 5000)
		if err != nil {
			return nil, err
		}
		defer cancel()
		sent, m, err := s.Engine.SendAndWait(ctx, in.Data, in.Mode, in.Ending, in.Expect.query(), in.Expect.CompleteOnly)
		if err != nil {
			return nil, fmt.Errorf("sent %d bytes, no retransmission: %w", sent.Bytes, s.failure(err))
		}
		return fields{"sent": sent, "match": m}, nil
	})
}
