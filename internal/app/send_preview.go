package app

import (
	"fmt"

	"github.com/Liccsu/wirepeek/internal/stream"
)

func (t *Terminal) Send(connectionID uint64, text, mode, ending string) error {
	return t.core.SendOnConnection(connectionID, text, mode, ending, nil)
}

type SendPreview struct {
	Bytes int    `json:"bytes"`
	Hex   string `json:"hex"`
}

// SendLength returns the encoded size before CRC without formatting a large HEX preview.
func (t *Terminal) SendLength(text, mode, ending string) (int, error) {
	b, err := stream.Encode(text, mode, ending)
	return len(b), err
}

// PreviewSend uses the wire encoder without acquiring a link or writing.
func (t *Terminal) PreviewSend(text, mode, ending string) (SendPreview, error) {
	return previewBytes(text, mode, ending, nil)
}

func (t *Terminal) PreviewSendCRC(text, mode, ending string, crc stream.CRC16Modbus) (SendPreview, error) {
	return previewBytes(text, mode, ending, &crc)
}

func (t *Terminal) SendCRC(connectionID uint64, text, mode, ending string, crc stream.CRC16Modbus) error {
	return t.core.SendOnConnection(connectionID, text, mode, ending, &crc)
}

func previewBytes(text, mode, ending string, crc *stream.CRC16Modbus) (SendPreview, error) {
	b, err := stream.EncodeWithCRC(text, mode, ending, crc)
	if err != nil {
		return SendPreview{}, err
	}
	return SendPreview{Bytes: len(b), Hex: fmt.Sprintf("% X", b)}, nil
}
