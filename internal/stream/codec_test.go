package stream

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
)

func TestTextCodecBytewiseAndSplit(t *testing.T) {
	for _, tc := range []struct{ name, text, raw string }{
		{"", "中", "e4b8ad"}, {"utf-8", "🧪", "f09fa7aa"}, {"gbk", "中", "d6d0"}, {"gbk", "€", "80"},
		{"gb18030", "文", "cec4"}, {"gb18030", "🧪", "9530e238"},
	} {
		t.Run(tc.name+tc.raw, func(t *testing.T) {
			codec, err := NewTextCodec(tc.name)
			if err != nil {
				t.Fatal(err)
			}
			b, err := codec.EncodeText(tc.text)
			if err != nil || hex.EncodeToString(b) != tc.raw {
				t.Fatal(b, err)
			}
			f := Framer{Codec: codec}
			for i, c := range b {
				f.Feed([]byte{c}, func([]byte, bool) { t.Fatal("early emit") })
				want := ""
				if i == len(b)-1 {
					want = tc.text
				}
				if f.Preview() != want || f.PreviewHex() != tc.raw[:(i+1)*2] {
					t.Fatal(i, f.Preview(), f.PreviewHex())
				}
			}
			f.Feed([]byte("\r\n"), func(raw []byte, continued bool) {
				line := codec.MakeLineAt(1, raw, continued, "stamp")
				if line.Hex != tc.raw+"0d0a" || line.Text != tc.text || continued || line.Time != "stamp" {
					t.Fatal(line)
				}
			})
			for split := 1; split < len(b); split++ {
				pad := strings.Repeat("x", MaxLineBytes-split)
				data := []byte(pad + string(b) + "\x00\xff\r\n")
				var got []Line
				for _, v := range data {
					f.Feed([]byte{v}, func(raw []byte, continued bool) {
						got = append(got, codec.MakeLineAt(uint64(len(got)+1), raw, continued, ""))
					})
				}
				if len(got) != 2 || !got[0].Continued || got[0].Text != pad || got[1].Text != tc.text+"·�" || got[0].Hex+got[1].Hex != hex.EncodeToString(data) {
					t.Fatalf("split %d: got %d lines", split, len(got))
				}
			}
		})
	}
}

func TestTextCodecInvalidAndBounded(t *testing.T) {
	if _, err := NewTextCodec("unknown"); err == nil {
		t.Fatal("unknown codec")
	}
	gbk, _ := NewTextCodec("gbk")
	if _, err := gbk.EncodeText("🧪"); err == nil {
		t.Fatal("unsupported character silently replaced")
	}
	if _, err := gbk.EncodeText("\xff"); err == nil {
		t.Fatal("invalid UTF-8")
	}
	gb, _ := NewTextCodec("gb18030")
	if _, err := gb.EncodeText(strings.Repeat("中", 22000)); err == nil {
		t.Fatal("oversize source")
	}
	if _, err := gb.EncodeText(strings.Repeat("ࠀ", 18000)); err == nil {
		t.Fatal("oversize encoded frame")
	}
	f := Framer{Codec: gb}
	raw := []byte{0x95, 0x30, 0xe2}
	f.Feed(raw, func([]byte, bool) { t.Fatal("unexpected emit") })
	if f.Preview() != "" {
		t.Fatal(f.Preview())
	}
	var flushed []byte
	f.Flush(func(b []byte, c bool) {
		flushed = bytes.Clone(b)
		if !strings.Contains(gb.MakeLineAt(1, b, c, "").Text, "�") {
			t.Fatal("lost truncated character")
		}
	})
	if !bytes.Equal(flushed, raw) || f.PendingBytes() != 0 {
		t.Fatal(flushed)
	}
}

func TestTextCodecSendBytesAndChecksum(t *testing.T) {
	codec, _ := NewTextCodec("gbk")
	opt := &CRC16Modbus{Order: "little"}
	got, err := codec.EncodeWithCRC("中文", "ascii", "crlf", opt)
	want, _ := EncodeWithCRC("D6 D0 CE C4 0D 0A", "hex", "raw", opt)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal(got, want, err)
	}
	raw, err := codec.EncodeWithCRC("FF 00 81", "hex", "raw", nil)
	if err != nil || !bytes.Equal(raw, []byte{255, 0, 129}) {
		t.Fatal(raw, err)
	}
	if got, err := codec.EncodeWithCRC("🧪", "ascii", "lf", opt); err == nil || got != nil {
		t.Fatal("unsupported command was encoded")
	}
	if got, err := codec.EncodeWithCRC("中", "ascii", "raw", &CRC16Modbus{Order: "big", Start: 2}); err == nil || got != nil {
		t.Fatal("range used UTF-8 length")
	}
}

func BenchmarkTextCodecLongLine(b *testing.B) {
	for _, name := range []string{"utf-8", "gbk", "gb18030"} {
		b.Run(name, func(b *testing.B) {
			codec, _ := NewTextCodec(name)
			f := Framer{Codec: codec}
			block, _ := codec.EncodeText(strings.Repeat("中文abc", 512))
			emit := func(raw []byte, continued bool) { _ = codec.MakeLineAt(1, raw, continued, "") }
			b.SetBytes(int64(len(block)))
			b.ReportAllocs()
			for b.Loop() {
				f.Feed(block, emit)
			}
		})
	}
}

func FuzzTextCodecChunking(f *testing.F) {
	f.Add([]byte(strings.Repeat("x", MaxLineBytes-4)+"\x85\x30\x81\x30"), uint16(7))
	f.Add([]byte("boot\r\n\xd6\xd0\xce\xc4\x00\xff"), uint16(1))
	f.Add([]byte(strings.Repeat("x", MaxLineBytes-3)+"\x95\x30\xe2\x38\n"), uint16(13))
	f.Fuzz(func(t *testing.T, input []byte, width uint16) {
		for _, name := range []string{"gbk", "gb18030"} {
			codec, _ := NewTextCodec(name)
			fr := Framer{Codec: codec}
			pos := 0
			var decoded []byte
			emit := func(raw []byte, continued bool) {
				if len(raw) == 0 || len(raw) > MaxLineBytes || !bytes.HasPrefix(input[pos:], raw) {
					t.Fatalf("%s invalid segment at %d", name, pos)
				}
				part, _ := codec.decode(raw, true)
				decoded = append(decoded, part...)
				line := codec.MakeLineAt(1, raw, continued, "")
				if line.Hex != hex.EncodeToString(raw) {
					t.Fatalf("%s lost raw bytes", name)
				}
				pos += len(raw)
			}
			n := max(1, int(width))
			for i := 0; i < len(input); i += n {
				fr.Feed(input[i:min(i+n, len(input))], emit)
				if fr.PendingBytes() >= MaxLineBytes {
					t.Fatal(name, "unbounded tail")
				}
			}
			fr.Flush(emit)
			whole, _ := codec.decode(input, true)
			if !bytes.Equal(decoded, whole) {
				t.Fatalf("%s segmented decode differs from whole stream", name)
			}
			if pos != len(input) {
				t.Fatal(name, "incomplete evidence")
			}
		}
	})
}

func TestGB18030MalformedPrefixes(t *testing.T) {
	c, _ := NewTextCodec("gb18030")
	for _, tc := range []struct {
		raw, preview, final string
		cut                 int
	}{
		{"\x81:", "�:", "�:", 2},
		{"\x81:\x810", "�:", "�:�0", 2},
		{"\x810A", "�0A", "�0A", 3},
		{"\x810\x81", "", "�0�", 0},
		{"\x850\x810", "�0", "�0�0", 2},
		{"\x810\x81:", "�0�:", "�0�:", 4},
		{"\xd6\xd0:\x810", "中:", "中:�0", 3},
	} {
		raw := []byte(tc.raw)
		if got, final, cut := c.PreviewText(raw), c.MakeLineAt(1, raw, false, "").Text, c.completePrefix(raw); got != tc.preview || final != tc.final || cut != tc.cut {
			t.Errorf("%x: preview %q final %q cut %d", raw, got, final, cut)
		}
	}
}
