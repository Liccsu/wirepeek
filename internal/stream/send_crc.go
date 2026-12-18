package stream

import (
	"encoding/binary"
	"fmt"
)

// CRC16Modbus selects a nonempty, zero-based byte range [Start, End) in
// the encoded message including its line ending. Nil End means through
// the last byte. Modbus RTU normally transmits the low byte first.
type CRC16Modbus struct {
	Start int    `json:"start"`
	End   *int   `json:"end,omitempty"`
	Order string `json:"order"`
}

// EncodeWithCRC appends two checksum bytes after the entire encoded frame,
// never inside the covered range. A nil option preserves ordinary sends.
func EncodeWithCRC(text, mode, ending string, option *CRC16Modbus) ([]byte, error) {
	return TextCodec{}.EncodeWithCRC(text, mode, ending, option)
}

// EncodeWithCRC transcodes only text before applying endings and CRC.
func (c TextCodec) EncodeWithCRC(text, mode, ending string, option *CRC16Modbus) ([]byte, error) {
	b, err := c.encode(text, mode, ending)
	if err != nil || option == nil {
		return b, err
	}
	end := len(b)
	if option.End != nil {
		end = *option.End
	}
	if option.Start < 0 || option.Start >= end || end > len(b) {
		return nil, fmt.Errorf("CRC16-Modbus: 覆盖范围须满足 0 ≤ 起点 < 终点 ≤ %d（字节）", len(b))
	}
	var order binary.AppendByteOrder
	switch option.Order {
	case "little":
		order = binary.LittleEndian
	case "big":
		order = binary.BigEndian
	default:
		return nil, fmt.Errorf("CRC16-Modbus: 请选择低字节或高字节在前")
	}
	crc := uint16(0xffff)
	for _, v := range b[option.Start:end] {
		crc ^= uint16(v)
		for range 8 {
			if crc&1 != 0 {
				crc = crc>>1 ^ 0xa001
			} else {
				crc >>= 1
			}
		}
	}
	return order.AppendUint16(b, crc), nil
}
