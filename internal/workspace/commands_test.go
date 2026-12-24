package workspace

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/Liccsu/wirepeek/internal/transport"
)

func TestProfileCommandsRoundTripAndBounds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	cfg := transport.Config{Kind: "tcp-client", Address: "127.0.0.1:4000", ReconnectMS: 500}
	end := 6
	item := Command{Data: "01 03 00 00 00 0A", Mode: "hex", Ending: "raw", CRC: &stream.CRC16Modbus{Order: "little", End: &end}}
	s := Default()
	s.Profiles = []Profile{{Name: "A", Config: cfg, Mode: "ascii", Ending: "lf", Commands: []Command{item, {Data: "{\n  \"id\": 1\n}", Mode: "ascii", Ending: "raw"}}}, {Name: "B", Config: cfg, Mode: "hex", Ending: "raw"}}
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil || !reflect.DeepEqual(got, s) {
		t.Fatal(got, err)
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]Command{
		{{Data: "z", Mode: "hex", Ending: "raw"}},
		{{Data: "x\r\ny", Mode: "ascii", Ending: "lf"}},
		{{Data: "x", Mode: "ascii", Ending: "raw", CRC: item.CRC}},
		{{Data: "", Mode: "ascii", Ending: "raw"}},
		{item, item},
		make([]Command, 33),
	} {
		s.Profiles[0].Commands = bad
		if err := Save(path, s); err == nil {
			t.Fatal("invalid command saved")
		}
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(after, original) {
			t.Fatal("failed save destroyed previous favorites")
		}
	}
}
