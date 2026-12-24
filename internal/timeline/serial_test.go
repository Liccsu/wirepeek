package timeline

import (
	"testing"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/transport"
)

func TestSerialChannelTimeline(t *testing.T) {
	f := transport.SerialFormat{Baud: 115200, DataBits: 8, Parity: "none", StopBits: "1"}
	s := exportedTimeline()
	s.Tabs[0].Serial = f
	assertTimelineRejected(t, s) // socket metadata cannot carry serial settings
	s.Tabs[0].Kind = "serial"
	for _, name := range []string{"COM7", "/dev/ttyACM0", "/dev/ttyUSB10"} {
		s.Tabs[0].Address = name
		assertTimelineRoundTrip(t, s)
	}
	original := s.Tabs[0]
	for _, name := range []string{"COM0", "COM07", "COM7\n", "/dev/ttyUSB00", "/dev/pts/1", "/tmp/x", "localhost:12"} {
		s.Tabs[0].Address = name
		assertTimelineRejected(t, s)
	}
	for _, mutate := range []func(*ChannelInfo){
		func(c *ChannelInfo) { c.Serial = transport.SerialFormat{} },
		func(c *ChannelInfo) { c.Serial.Baud = 12000001 },
		func(c *ChannelInfo) { c.Serial.DataBits = 9 },
		func(c *ChannelInfo) { c.Serial.StopBits = "3" },
		func(c *ChannelInfo) { c.Serial.Parity = "unknown" },
		func(c *ChannelInfo) { c.Encoding = "mixed" },
	} {
		s.Tabs[0] = original
		mutate(&s.Tabs[0])
		assertTimelineRejected(t, s)
	}
	s.Tabs = []ChannelInfo{original, original}
	s.Tabs[1].ID++
	s.Sample.Channels = append(s.Sample.Channels, engine.TimelineChannel{})
	assertTimelineRejected(t, s)
	s.Tabs[1].Address = "COM8"
	assertTimelineRoundTrip(t, s)
}

func TestSerialChannelTriggerWindow(t *testing.T) {
	s := exportedTimeline()
	s.Schema = SchemaV2
	s.Tabs[0] = ChannelInfo{ID: 5, Kind: "serial", Address: "/dev/ttyACM0", Encoding: "utf-8",
		Serial: transport.SerialFormat{Baud: 9600, DataBits: 7, Parity: "even", StopBits: "2"}}
	src, peer := &s.Sample.Channels[1], &s.Sample.Channels[0]
	src.Omitted = 0
	src.Window = &engine.TimelineWindow{Relation: "equal"}
	peer.Window = &engine.TimelineWindow{Uncertain: true, Relation: "unknown"}
	assertTimelineRoundTrip(t, s)
	s.Trigger.Channel = 0
	assertTimelineRejected(t, s)
}
