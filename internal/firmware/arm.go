// Package firmware inspects user-selected firmware independently of ingestion.
package firmware

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
)

const MaxSize = 64 << 20

var errImage = errors.New("需要带静态符号表的 ARM 小端 ELF32 可执行文件（最大 64 MiB）")

type Match struct {
	sourceMD5 [16]byte
	Source    string `json:"source,omitempty"`
	Name      string `json:"name,omitempty"`
	Offset    uint32 `json:"offset"`
	Status    string `json:"status"`
}

type Result struct {
	BuildID        string  `json:"buildId,omitempty"`
	TriggerBuildID string  `json:"triggerBuildId,omitempty"`
	SHA256         string  `json:"sha256"`
	Matches        []Match `json:"matches"`
}

// Resolve returns candidates in input order, never proof of device identity.
// Optional line numbers never replace or disambiguate function candidates.
func Resolve(ctx context.Context, data []byte, addresses []uint32) (Result, error) {
	return resolve(ctx, data, addresses, nil)
}
func resolve(ctx context.Context, data []byte, addresses []uint32, cache *Cache) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if len(data) > MaxSize || len(addresses) > 16 || len(addresses) == 0 {
		return Result{}, errImage
	}
	sections, namesIndex, err := imageSections(data)
	if err != nil {
		return Result{}, err
	}
	var table *elf.Section32
	for i := range sections {
		s := &sections[i]
		if s.Type == uint32(elf.SHT_SYMTAB) {
			if table != nil {
				return Result{}, errImage
			}
			table = s
		}
	}
	if table == nil || !validSection(data, table, elf.SHT_SYMTAB) || table.Entsize != 16 || table.Size%16 != 0 ||
		table.Size/16 > 262144 || table.Link >= uint32(len(sections)) {
		return Result{}, errImage
	}
	names := &sections[table.Link]
	if !validSection(data, names, elf.SHT_STRTAB) {
		return Result{}, errImage
	}
	strings := data[names.Off : names.Off+names.Size]
	if strings[0] != 0 || strings[len(strings)-1] != 0 {
		return Result{}, errImage
	}

	payload := data
	hash := sha256.New()
	for len(payload) > 0 {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		n := min(len(payload), 1<<20)
		hash.Write(payload[:n])
		payload = payload[n:]
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	fingerprint := fmt.Sprintf("%x", hash.Sum(nil))

	if cache != nil && fingerprint == cache.result.SHA256 && slices.Equal(addresses, cache.addresses) {
		cached := cache.result
		cached.Matches = slices.Clone(cached.Matches)
		return cached, nil
	}
	out := Result{BuildID: buildID(data, sections, namesIndex), SHA256: fingerprint, Matches: make([]Match, len(addresses))}
	for i := range out.Matches {
		out.Matches[i].Status = "unknown"
	}
	// STN_UNDEF at index zero never identifies code.
	var unusable [16]bool
	for pos := uint32(16); pos < table.Size; pos += 16 {
		if pos%16384 == 0 {
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
		}
		var sym elf.Sym32
		if !decode(data, table.Off+pos, &sym) {
			return Result{}, errImage
		}
		// AAELF32 § Symbol values: Thumb STT_FUNC symbols have bit zero set.
		if elf.ST_TYPE(sym.Info) != elf.STT_FUNC || sym.Value&1 == 0 || sym.Size == 0 || sym.Shndx == 0 || int(sym.Shndx) >= len(sections) {
			continue
		}
		s := &sections[sym.Shndx]
		const executable = uint32(elf.SHF_EXECINSTR | elf.SHF_ALLOC)
		start := sym.Value &^ 1
		end := uint64(start) + uint64(sym.Size)
		if s.Flags&executable != executable || start < s.Addr || end > 1<<32 || end > uint64(s.Addr)+uint64(s.Size) ||
			!validSection(data, s, elf.SHT_PROGBITS) {
			continue
		}
		var name []byte
		decoded := false
		for i, addr := range addresses {
			pc := addr &^ 1
			if pc >= 0xf0000000 || pc < start || uint64(pc) >= end {
				continue
			}
			m := &out.Matches[i]
			if m.Status == "ambiguous" {
				continue
			}
			if !decoded {
				name = symbolName(strings, sym.Name)
				decoded = true
			}
			if len(name) == 0 {
				unusable[i] = true
				if m.Status == "matched" {
					*m = Match{Status: "ambiguous"}
				}
				continue
			}
			offset := pc - start
			if unusable[i] || (m.Status == "matched" && (m.Offset != offset || m.Name != string(name))) {
				*m = Match{Status: "ambiguous"}
			} else if m.Status == "unknown" {
				*m = Match{Name: string(name), Offset: offset, Status: "matched"}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	sourceRows(ctx, data, sections, namesIndex, addresses, out.Matches)
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if cache != nil {
		cache.addresses = slices.Clone(addresses)
		cache.result = out
		cache.result.Matches = slices.Clone(out.Matches)
	}
	return out, nil
}

func imageSections(data []byte) ([]elf.Section32, uint16, error) {
	var h elf.Header32
	if !decode(data, 0, &h) || string(h.Ident[:7]) != "\x7fELF\x01\x01\x01" ||
		h.Version != 1 || h.Type != uint16(elf.ET_EXEC) || h.Machine != uint16(elf.EM_ARM) ||
		h.Ehsize != 52 || h.Shentsize != 40 || h.Shnum == 0 || h.Shnum > 4096 || h.Shoff < 52 ||
		uint64(h.Shoff)+uint64(h.Shnum)*40 > uint64(len(data)) {
		return nil, 0, errImage
	}
	sections := make([]elf.Section32, h.Shnum)
	for i := range sections {
		s := &sections[i]
		if !decode(data, h.Shoff+uint32(i)*40, s) {
			return nil, 0, errImage
		}
	}
	return sections, h.Shstrndx, nil
}

func validSection(data []byte, s *elf.Section32, kind elf.SectionType) bool {
	return s.Type == uint32(kind) && s.Flags&uint32(elf.SHF_COMPRESSED) == 0 && s.Size > 0 && uint64(s.Off)+uint64(s.Size) <= uint64(len(data))
}

func decode(data []byte, offset uint32, v any) bool {
	if uint64(offset) >= uint64(len(data)) {
		return false
	}
	_, err := binary.Decode(data[offset:], binary.LittleEndian, v)
	return err == nil
}

func symbolName(names []byte, offset uint32) []byte {
	if offset >= uint32(len(names)) {
		return nil
	}
	name := names[offset:min(offset+257, uint32(len(names)))]
	n := bytes.IndexByte(name, 0)
	if n <= 0 {
		return nil
	}
	for _, b := range name[:n] {
		if b < 0x21 || b > 0x7e {
			return nil
		}
	}
	return name[:n]
}
