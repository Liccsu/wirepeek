package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/workspace"
)

type ExchangeRequest struct {
	ConnectionID uint64            `json:"connectionId"`
	Command      workspace.Command `json:"command"`
	Expect       engine.Query      `json:"expect"`
	CompleteOnly bool              `json:"completeOnly"`
	TimeoutMS    int               `json:"timeoutMs"`
}

// Preserve the actual receipt even on timeout, disconnect or partial write.
// ElapsedMS is host-observed duration, not device execution time.
type ExchangeResult struct {
	Failure   *engine.ExchangeFailure `json:"failure,omitempty"`
	Sent      engine.Receipt          `json:"sent"`
	Match     *engine.Match           `json:"match,omitempty"`
	ElapsedMS int64                   `json:"elapsedMs"`
	Timeout   bool                    `json:"timeout"`
	Error     string                  `json:"error,omitempty"`
}

func (t *Terminal) Exchange(req ExchangeRequest) ExchangeResult {
	if req.ConnectionID == 0 {
		return ExchangeResult{Error: "请连接后重新预览"}
	}
	if req.TimeoutMS < 1 || req.TimeoutMS > 120000 {
		return ExchangeResult{Error: "等待时间须为 1–120000 ms"}
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(req.TimeoutMS)*time.Millisecond)
	defer cancel()
	c := req.Command
	sent, reply, failure, err := t.core.SendAndWaitCRC(ctx, c.Data, c.Mode, c.Ending, c.CRC, req.Expect, req.CompleteOnly, req.ConnectionID)
	result := ExchangeResult{Failure: failure, Sent: sent, ElapsedMS: time.Since(start).Milliseconds()}
	if err != nil {
		result.Error = err.Error()
		result.Timeout = errors.Is(err, context.DeadlineExceeded)
	} else {
		result.Match = &reply
	}
	return result
}

// ValidateExchange checks a queued expectation without taking a writer
// reservation. The command was already encoded by PreviewSend[CRC].
func (t *Terminal) ValidateExchange(req ExchangeRequest) error {
	if req.TimeoutMS < 1 || req.TimeoutMS > 120000 {
		return fmt.Errorf("等待时间须为 1–120000 ms")
	}
	return engine.ValidateMatch(req.Expect)
}
