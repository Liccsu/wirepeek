package firmware

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
)

// Accept one conventional GNU note, never a partial ID or a prefix of one.
// Linkers may supply arbitrary identifiers. This is not device authentication.
func buildID(data []byte, sections []elf.Section32, namesIndex uint16) string {
	if namesIndex == 0 || int(namesIndex) >= len(sections) {
		return ""
	}
	names := &sections[namesIndex]
	if !validSection(data, names, elf.SHT_STRTAB) {
		return ""
	}
	labels := data[names.Off : names.Off+names.Size]
	var id string
	for i := range sections {
		s := &sections[i]
		if !bytes.Equal(symbolName(labels, s.Name), []byte(".note.gnu.build-id")) {
			continue
		}
		if id != "" || !validSection(data, s, elf.SHT_NOTE) || s.Size < 24 || s.Size > 80 {
			return ""
		}
		note := data[s.Off : s.Off+s.Size]
		order := binary.LittleEndian
		n := order.Uint32(note[4:])
		if order.Uint32(note) != 4 || order.Uint32(note[8:]) != 3 || string(note[12:16]) != "GNU\x00" ||
			n < 8 || n > 64 || 16+((n+3)&^3) != s.Size {
			return ""
		}
		value := note[16 : 16+n]
		if bytes.Count(value, []byte{0}) == len(value) {
			return ""
		}
		id = hex.EncodeToString(value)
	}
	return id
}

// WithTriggerID applies capture-specific evidence only after file cache lookup.
func (r Result) WithTriggerID(id string) Result {
	r.TriggerBuildID = id
	if r.BuildID != "" && id != "" && r.BuildID != id {
		r.Matches = []Match{}
	}
	return r
}
