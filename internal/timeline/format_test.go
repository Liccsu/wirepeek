package timeline

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/stream"
)

func TestDesktopTimelineJSON(t *testing.T) {
	snap := DesktopTimeline{
		Tabs: []ChannelInfo{{ID: 8, Kind: "tcp", Address: "localhost:42"}},
		Sample: engine.Timeline{Channels: []engine.TimelineChannel{
			{Lines: []stream.Line{{ID: 5, Hex: "ff"}}, Received: []time.Time{{}}, PendingGap: 3, DroppedBytes: 4},
			{},
		}},
	}
	b, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"tabs":[{"id":8`, `"sample":{"Channels":[`, `"Lines":[{"id":5`, `"hex":"ff"`, `"Received":["0001-01-01T00:00:00Z"]`, `"PendingGap":3`, `"DroppedBytes":4`, `"Lines":null`, `"Order":null`} {
		if !strings.Contains(string(b), key) {
			t.Fatalf("missing %s in %s", key, b)
		}
	}
}
