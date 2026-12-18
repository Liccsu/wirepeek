package stream

import (
	"fmt"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/simplifiedchinese"
)

// TextCodec is immutable. The zero value is the original UTF-8 path.
type TextCodec struct {
	kind uint8
}

const (
	gbk = iota + 1
	gb18030
)

func (c TextCodec) charset() encoding.Encoding {
	switch c.kind {
	case gbk:
		return simplifiedchinese.GBK
	case gb18030:
		return simplifiedchinese.GB18030
	default:
		return nil
	}
}

func NewTextCodec(name string) (TextCodec, error) {
	switch name {
	case "", "utf-8":
		return TextCodec{}, nil
	case "gbk":
		return TextCodec{gbk}, nil
	case "gb18030":
		return TextCodec{gb18030}, nil
	default:
		return TextCodec{}, fmt.Errorf("unknown text encoding %q", name)
	}
}

// EncodeText never substitutes unsupported characters. Both limits exclude
// the separately selected line ending and optional checksum.
func (c TextCodec) EncodeText(text string) ([]byte, error) {
	if len(text) > 65536 {
		return nil, fmt.Errorf("send exceeds 64 KiB")
	}
	if !utf8.ValidString(text) {
		return nil, fmt.Errorf("invalid UTF-8 input")
	}
	if c.kind == 0 {
		return []byte(text), nil
	}
	b, err := c.charset().NewEncoder().Bytes([]byte(text))
	if err != nil {
		return nil, err
	}
	if len(b) > 65536 {
		return nil, fmt.Errorf("encoded send exceeds 64 KiB")
	}
	return b, nil
}

// gbWidth returns the number of original bytes in one GBK/GB18030
// character, zero for an incomplete prefix, or one to resync on a bad lead.
// In particular, x/text v0.43.0 accepts ':' through '?' as second digits.
// Never let an invalid sequence consume following ASCII or a new lead byte.
func (c TextCodec) gbWidth(b []byte) int {
	if b[0] < 0x81 || b[0] > 0xfe {
		return 1
	}
	if len(b) < 2 {
		return 0
	}
	if b[1] >= 0x40 && b[1] <= 0xfe && b[1] != 0x7f {
		return 2
	}
	if c.kind != gb18030 || b[1] < '0' || b[1] > '9' {
		return 1
	}
	if len(b) < 3 {
		return 0
	}
	if b[2] < 0x81 || b[2] > 0xfe {
		return 1
	}
	if len(b) < 4 {
		return 0
	}
	if b[3] < '0' || b[3] > '9' {
		return 1
	}
	// Unassigned pointers between the BMP and supplementary planes or
	// above U+10FFFF consume only the lead, matching the decoder.
	ptr := ((int(b[0]-0x81)*10+int(b[1]-'0'))*126+int(b[2]-0x81))*10 + int(b[3]-'0')
	if ptr >= 39420 && ptr < 189000 || ptr > 1237575 {
		return 1
	}
	return 4
}

// Decode only complete units for live previews. At EOF, incomplete leads
// become replacement characters and the remaining bytes are reconsidered.
func (c TextCodec) decode(raw []byte, final bool) ([]byte, int) {
	if c.kind == 0 {
		if !final {
			raw = raw[:completePrefix(raw)]
		}
		return raw, len(raw)
	}
	dst := make([]byte, 3*len(raw))
	d := c.charset().NewDecoder()
	used, n := 0, 0
	for used < len(raw) {
		if raw[used] < 0x80 {
			dst[n] = raw[used]
			n++
			used++
			continue
		}
		width := c.gbWidth(raw[used:])
		if width == 0 {
			if !final {
				break
			}
			width = 1
		}
		// At most three UTF-8 bytes per source byte, including U+FFFD.
		written, _, _ := d.Transform(dst[n:], raw[used:used+width], true)
		n += written
		used += width
	}
	return dst[:n], used
}

func (c TextCodec) PreviewText(raw []byte) string {
	decoded, _ := c.decode(raw, false)
	return display(decoded)
}

func (c TextCodec) completePrefix(raw []byte) int {
	if c.kind == 0 {
		return completePrefix(raw)
	}
	used := 0
	for used < len(raw) {
		width := c.gbWidth(raw[used:])
		if width == 0 {
			break
		}
		used += width
	}
	return used
}

// TextAfterMark skips a character split by the cursor. Its trailing bytes are new for Hex, but decoding
// them alone would invent replacement characters at the start of a reply.
func (c TextCodec) TextAfterMark(b []byte, offset int, partial bool) []byte {
	if offset < 0 || offset > len(b) {
		return nil
	}
	if c.kind != 0 {
		// GB trail bytes can look like ASCII or lead bytes. Scan from the
		// start of this bounded segment to disambiguate them.
		pos := 0
		for pos < offset {
			width := c.gbWidth(b[pos:])
			if width == 0 {
				if partial {
					return nil
				}
				width = 1
			}
			pos += width
		}
		return b[pos:]
	}
	if offset == len(b) || utf8.RuneStart(b[offset]) {
		return b[offset:]
	}
	for i := offset - 1; i >= max(0, offset-utf8.UTFMax+1); i-- {
		if !utf8.RuneStart(b[i]) {
			continue
		}
		if partial && !utf8.FullRune(b[i:]) {
			return nil
		}
		_, size := utf8.DecodeRune(b[i:])
		return b[max(offset, i+size):]
	}
	return b[offset:]
}
