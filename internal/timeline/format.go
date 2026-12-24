// Package timeline defines the saved multi-channel recording format.
package timeline

import (
	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/transport"
)

const (
	SchemaV1 = "wirepeek.timeline.v1"
	SchemaV2 = "wirepeek.timeline.v2"
)

type ChannelInfo struct {
	Serial   transport.SerialFormat `json:"serial,omitzero"`
	ID       uint64                 `json:"id"`
	Kind     string                 `json:"kind"`
	Address  string                 `json:"address"`
	Encoding string                 `json:"encoding"`
}

type DesktopTimeline struct {
	Trigger *engine.TimelineTrigger `json:"trigger,omitempty"`
	Schema  string                  `json:"schema"`
	ID      uint64                  `json:"id"`
	Tabs    []ChannelInfo           `json:"tabs"`
	Sample  engine.Timeline         `json:"sample"`
}
