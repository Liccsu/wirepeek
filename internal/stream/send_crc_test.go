package stream

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestSendCRC16Modbus(t *testing.T) {
	end := 10
	for _, tc := range []struct {
		name, data, mode, ending string
		crc                      CRC16Modbus
		want                     string
	}{
		{"check", "123456789", "ascii", "raw", CRC16Modbus{Order: "little"}, "31 32 33 34 35 36 37 38 39 37 4B"},
		{"registers", "01 03 00 00 00 0A", "hex", "raw", CRC16Modbus{Order: "little"}, "01 03 00 00 00 0A C5 CD"},
		{"big endian", "01 03 00 00 00 0A", "hex", "raw", CRC16Modbus{Order: "big"}, "01 03 00 00 00 0A CD C5"},
		{"exclude header and CRLF", "A123456789", "ascii", "crlf", CRC16Modbus{Start: 1, End: &end, Order: "little"}, "41 31 32 33 34 35 36 37 38 39 0D 0A 37 4B"},
		{"UTF-8 byte offsets", "中123456789", "ascii", "raw", CRC16Modbus{Start: 3, Order: "big"}, "E4 B8 AD 31 32 33 34 35 36 37 38 39 4B 37"},
		{"cover line ending", "01 03 00 00 00", "hex", "lf", CRC16Modbus{Order: "little"}, "01 03 00 00 00 0A C5 CD"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := EncodeWithCRC(tc.data, tc.mode, tc.ending, &tc.crc)
			if err != nil || fmt.Sprintf("% X", b) != tc.want {
				t.Fatalf("frame = % X, err = %v", b, err)
			}
		})
	}
}

func TestSendCRCInvalidAndLegacy(t *testing.T) {
	zero, one, negative, over := 0, 1, -1, 4
	for _, bad := range []CRC16Modbus{
		{}, {Order: "LE"}, {Order: "little", Start: -1}, {Order: "little", Start: 3},
		{Order: "little", End: &zero}, {Order: "little", End: &negative},
		{Order: "little", Start: 1, End: &one}, {Order: "little", Start: 2, End: &one}, {Order: "little", End: &over},
	} {
		if b, err := EncodeWithCRC("abc", "ascii", "raw", &bad); err == nil || b != nil {
			t.Fatal("invalid CRC produced bytes", bad, b)
		}
	}
	valid := CRC16Modbus{Order: "little"}
	for _, bad := range []string{"", "0", "xx", strings.Repeat("A", 65537)} {
		if b, err := EncodeWithCRC(bad, "hex", "raw", &valid); err == nil || b != nil {
			t.Fatal("invalid input produced bytes", len(b))
		}
	}
	for _, ending := range []string{"lf", "crlf", "raw"} {
		data := strings.Repeat("X", 65536)
		b, err := EncodeWithCRC(data, "ascii", ending, nil)
		legacy, _ := Encode(data, "ascii", ending)
		if err != nil || !bytes.Equal(b, legacy) {
			t.Fatal(ending, err)
		}
		full, err := EncodeWithCRC(data, "ascii", ending, &valid)
		if err != nil || len(full) != len(legacy)+2 || !bytes.HasPrefix(full, legacy) {
			t.Fatal(ending, err)
		}
	}
}
